let widget: string | null = null;
let resolver: ((token: string | null) => void) | null = null;

// Lazily loads the Turnstile script and renders a dark, interaction-only
// widget in execute mode. Nothing runs until the caller asks for a token.
export function getToken(siteKey: string, box: HTMLElement): Promise<string | null> {
  if (!siteKey) return Promise.resolve("");
  box.hidden = false;
  return new Promise((resolve) => {
    let settled = false;
    let timer = 0;
    const finish = (token: string | null) => {
      if (settled) return;
      settled = true;
      if (timer) window.clearTimeout(timer);
      resolver = null;
      if (token) box.hidden = true;
      resolve(token);
    };
    resolver = finish;
    const setup = (ts: any) => {
      if (!ts || typeof ts.render !== "function") { finish(null); return; }
      try {
        if (!widget) {
          widget = ts.render("#turnstile", {
            sitekey: siteKey,
            theme: "dark",
            appearance: "interaction-only",
            execution: "execute",
            callback: (token: string) => resolver?.(token || null),
            "error-callback": () => finish(null),
            "timeout-callback": () => finish(null),
          });
        } else {
          ts.reset(widget);
        }
        if (typeof ts.execute === "function") {
          const run = ts.execute(widget);
          if (run && typeof run.catch === "function") run.catch(() => finish(null));
        }
      } catch {
        finish(null);
      }
    };
    const existing = (window as any).turnstile;
    if (existing && typeof existing.render === "function") { setup(existing); return; }
    let script = document.getElementById("cf-turnstile-script") as HTMLScriptElement | null;
    if (script) {
      script.addEventListener("load", () => setup((window as any).turnstile), { once: true });
      script.addEventListener("error", () => finish(null), { once: true });
    } else {
      script = document.createElement("script");
      script.id = "cf-turnstile-script";
      script.src = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";
      script.async = true;
      script.onload = () => setup((window as any).turnstile);
      script.onerror = () => finish(null);
      document.head.appendChild(script);
    }
    timer = window.setTimeout(() => { if (!settled) finish(null); }, 30000);
  });
}
