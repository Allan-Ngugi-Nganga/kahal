// Package stats stores small, privacy-friendly aggregate counters in Valkey.
// It never stores IP addresses, user IDs, cookies, or message content.
package stats

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	valkeyTimeout = 2 * time.Second
	peakLua       = `local v=tonumber(redis.call("HGET",KEYS[1],ARGV[1]) or "0") local n=tonumber(ARGV[2]) if n>v then redis.call("HSET",KEYS[1],ARGV[1],ARGV[2]) return n end return v`
)

// Backend is the small set of Valkey operations the stats store needs.
type Backend interface {
	HIncrBy(ctx context.Context, key, field string, n int64) error
	HMax(ctx context.Context, key, field string, n int64) error
	SAdd(ctx context.Context, key string, members []string) error
	HGetAll(ctx context.Context, key string) (map[string]string, error)
	SCard(ctx context.Context, key string) (int64, error)
	PFAdd(ctx context.Context, key string, members []string) error
	PFCount(ctx context.Context, key string) (int64, error)
}

// valkeyClient is a minimal RESP2 client. It deliberately has no third-party
// dependency: only the handful of commands used by this package are needed.
type valkeyClient struct {
	addr    string
	timeout time.Duration

	mu   sync.Mutex
	conn net.Conn
	r    *bufio.Reader
}

func newValkeyClient(addr string) *valkeyClient {
	return &valkeyClient{addr: addr, timeout: valkeyTimeout}
}

func (c *valkeyClient) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked()
}

func (c *valkeyClient) dropLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
		c.r = nil
	}
}

func (c *valkeyClient) do(ctx context.Context, args ...string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("stats: empty command")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		d := net.Dialer{Timeout: c.timeout}
		conn, err := d.DialContext(ctx, "tcp", c.addr)
		if err != nil {
			return nil, err
		}
		c.conn = conn
		c.r = bufio.NewReader(conn)
	}
	deadline := time.Now().Add(c.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.conn.SetDeadline(deadline)
	if err := writeCommand(c.conn, args); err != nil {
		c.dropLocked()
		return nil, err
	}
	reply, err := readReply(c.r)
	if err != nil {
		c.dropLocked()
		return nil, err
	}
	return reply, nil
}

func writeCommand(w io.Writer, args []string) error {
	if _, err := fmt.Fprintf(w, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(w, "$%d\r\n", len(arg)); err != nil {
			return err
		}
		if _, err := io.WriteString(w, arg+"\r\n"); err != nil {
			return err
		}
	}
	return nil
}

func readReply(r *bufio.Reader) (any, error) {
	prefix, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	switch prefix {
	case '+':
		return line, nil
	case '-':
		return nil, errors.New("valkey: " + line)
	case ':':
		return strconv.ParseInt(line, 10, 64)
	case '$':
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(line)
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, n)
		for i := range out {
			out[i], err = readReply(r)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	default:
		return nil, fmt.Errorf("valkey: unknown reply prefix %q", prefix)
	}
}

func asInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	default:
		return 0
	}
}

// valkeyBackend implements Backend over the minimal RESP client.
type valkeyBackend struct{ client *valkeyClient }

func newValkeyBackend(addr string) *valkeyBackend {
	return &valkeyBackend{client: newValkeyClient(addr)}
}

func (b *valkeyBackend) close() { b.client.close() }

func (b *valkeyBackend) HIncrBy(ctx context.Context, key, field string, n int64) error {
	_, err := b.client.do(ctx, "HINCRBY", key, field, strconv.FormatInt(n, 10))
	return err
}

func (b *valkeyBackend) HMax(ctx context.Context, key, field string, n int64) error {
	_, err := b.client.do(ctx, "EVAL", peakLua, "1", key, field, strconv.FormatInt(n, 10))
	return err
}

func (b *valkeyBackend) SAdd(ctx context.Context, key string, members []string) error {
	if len(members) == 0 {
		return nil
	}
	args := append([]string{"SADD", key}, members...)
	_, err := b.client.do(ctx, args...)
	return err
}

func (b *valkeyBackend) HGetAll(ctx context.Context, key string) (map[string]string, error) {
	reply, err := b.client.do(ctx, "HGETALL", key)
	if err != nil {
		return nil, err
	}
	arr, _ := reply.([]any)
	out := make(map[string]string, len(arr)/2)
	for i := 0; i+1 < len(arr); i += 2 {
		k, _ := arr[i].(string)
		v, _ := arr[i+1].(string)
		if k != "" {
			out[k] = v
		}
	}
	return out, nil
}

func (b *valkeyBackend) SCard(ctx context.Context, key string) (int64, error) {
	reply, err := b.client.do(ctx, "SCARD", key)
	if err != nil {
		return 0, err
	}
	return asInt(reply), nil
}

func (b *valkeyBackend) PFAdd(ctx context.Context, key string, members []string) error {
	if len(members) == 0 {
		return nil
	}
	args := append([]string{"PFADD", key}, members...)
	_, err := b.client.do(ctx, args...)
	return err
}

func (b *valkeyBackend) PFCount(ctx context.Context, key string) (int64, error) {
	reply, err := b.client.do(ctx, "PFCOUNT", key)
	if err != nil {
		return 0, err
	}
	return asInt(reply), nil
}
