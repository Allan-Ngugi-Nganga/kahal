type Msg = { id?: string; text?: string; me: boolean };
type Api = {
  get(id: string): Msg | null;
  reply(id: string): void;
  react(id: string, emoji: string): void;
};
const api = () => (window as any).KahalChatUI as Api | undefined;
const QUICK = ["👍", "❤️", "😂", "😮", "😢", "🙏"];
const SETS: Record<string, string[]> = {
  "😀": ["😀", "😃", "😄", "😁", "😆", "😅", "😂", "🤣", "😊", "😇", "🙂", "😉", "😍", "🥰", "😘", "😋", "😜", "🤪", "🤨", "🧐", "🤓", "😎", "🥳", "😏", "😒", "😞", "😔", "😟", "😕", "🙁", "😣", "😖", "😫", "😩", "🥺", "😢", "😭", "😤", "😠", "😡", "🤯", "😳", "🥵", "🥶", "😱", "😨", "😰", "😥", "🤗", "🤔", "🤐", "😬", "🙄", "😴", "🤤", "😪", "😵", "🤒"],
  "👍": ["👍", "👎", "👌", "✌️", "🤞", "🤟", "🤘", "🤙", "👈", "👉", "👆", "👇", "☝️", "🙋", "🙌", "🤷", "🙏", "🤝", "👏", "💪", "🖐️", "👋", "✊", "👊", "☺️"],
  "❤️": ["❤️", "🧡", "💛", "💚", "💙", "💜", "🖤", "🤍", "🤎", "💔", "💕", "💞", "💓", "💗", "💖", "💝", "💘", "💯", "🔥", "✨", "🌟", "💫", "⚡", "🌈"],
  "🐶": ["🐶", "🐱", "🐭", "🐹", "🐰", "🦊", "🐻", "🐼", "🐨", "🐯", "🦁", "🐮", "🐷", "🐸", "🐵", "🐔", "🐧", "🐦", "🦄", "🐝", "🐢", "🐙", "🦋", "🐳"],
  "🍕": ["🍏", "🍎", "🍊", "🍋", "🍌", "🍉", "🍇", "🍓", "🍒", "🍑", "🥭", "🍍", "🥥", "🥝", "🍅", "🥑", "🍔", "🍟", "🍕", "🌭", "🍿", "🧁", "🍰", "🎂"],
  "🎉": ["🎉", "🎊", "🎁", "🏆", "⚽", "🏀", "🎮", "🎸", "🎧", "🚀", "📱", "💻", "📷", "💡", "🍀", "🌊", "☀️", "🌙", "⭐", "🕯️", "💬", "✅", "❌", "👀"],
};
let picker: HTMLElement | null = null;
let pickerFor = "";
let panel: HTMLElement | null = null;

function ensureStyles(): void {
  if (document.getElementById("chatui-css")) return;
  const l = document.createElement("link");
  l.id = "chatui-css";
  l.rel = "stylesheet";
  l.href = "/static/chatui.css?v=0.4.15";
  document.head.appendChild(l);
}
function closePicker(): void {
  if (picker) picker.remove();
  picker = null;
  pickerFor = "";
}
function closePanel(): void {
  if (panel) panel.remove();
  panel = null;
  const b = document.getElementById("emoji-btn");
  if (b) b.setAttribute("aria-expanded", "false");
}
function openPanel(pick: (emoji: string) => void, mode: "react" | "compose"): void {
  closePanel();
  const composer = document.querySelector(".composer");
  if (!composer) return;
  const p = document.createElement("div");
  p.className = "emoji-panel";
  p.dataset.mode = mode;
  p.setAttribute("role", "dialog");
  p.setAttribute("aria-label", "Emoji");
  const tabs = document.createElement("div");
  tabs.className = "emoji-tabs";
  const grid = document.createElement("div");
  grid.className = "emoji-grid";
  const cats = Object.keys(SETS);
  const render = (cat: string) => {
    grid.textContent = "";
    for (const e of SETS[cat]) {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = e;
      b.setAttribute("aria-label", e);
      b.addEventListener("click", (ev) => {
        ev.stopPropagation();
        pick(e);
        if (mode === "react") closePanel();
      });
      grid.appendChild(b);
    }
    for (const t of [...tabs.children] as HTMLElement[]) {
      t.classList.toggle("on", t.dataset.cat === cat);
    }
  };
  for (const cat of cats) {
    const b = document.createElement("button");
    b.type = "button";
    b.dataset.cat = cat;
    b.textContent = cat;
    b.setAttribute("aria-label", cat);
    b.addEventListener("click", (ev) => {
      ev.stopPropagation();
      render(cat);
    });
    tabs.appendChild(b);
  }
  p.append(tabs, grid);
  composer.prepend(p);
  panel = p;
  const btn = document.getElementById("emoji-btn");
  if (btn) btn.setAttribute("aria-expanded", "true");
  render(cats[0]);
}
function insertEmoji(input: HTMLTextAreaElement, emoji: string): void {
  if (input.disabled) return;
  const v = input.value;
  if ((v + emoji).length > 500) return;
  const s = input.selectionStart ?? v.length;
  const e = input.selectionEnd ?? v.length;
  input.setRangeText(emoji, s, e, "end");
  input.focus();
  input.dispatchEvent(new Event("input", { bubbles: true }));
}
function openPicker(row: HTMLElement, id: string): void {
  closePicker();
  const el = document.createElement("div");
  el.className = "react-picker";
  el.setAttribute("role", "group");
  el.setAttribute("aria-label", "React");
  for (const emoji of QUICK) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = emoji;
    b.setAttribute("aria-label", "React " + emoji);
    b.addEventListener("click", (ev) => {
      ev.stopPropagation();
      api()?.react(id, emoji);
      closePicker();
    });
    el.appendChild(b);
  }
  const more = document.createElement("button");
  more.type = "button";
  more.className = "react-more";
  more.textContent = "＋";
  more.setAttribute("aria-label", "More emojis");
  more.addEventListener("click", (ev) => {
    ev.stopPropagation();
    closePicker();
    openPanel((e) => api()?.react(id, e), "react");
  });
  el.appendChild(more);
  row.appendChild(el);
  picker = el;
  pickerFor = id;
}

function initComposer(): void {
  const input = document.getElementById("message-input") as HTMLTextAreaElement | null;
  const send = document.getElementById("send-btn");
  const composer = document.querySelector(".composer");
  if (!input || !send || !composer) return;
  const row = composer.querySelector(".composer-in");
  if (!row) return;
  const btn = document.createElement("button");
  btn.id = "emoji-btn";
  btn.type = "button";
  btn.className = "mic-btn emoji-btn";
  btn.textContent = "😊";
  btn.title = "Emoji";
  btn.setAttribute("aria-label", "Emoji");
  btn.setAttribute("aria-expanded", "false");
  row.insertBefore(btn, document.getElementById("mic-btn") || send);
  btn.addEventListener("click", (ev) => {
    ev.stopPropagation();
    if (panel && panel.dataset.mode === "compose") {
      closePanel();
      return;
    }
    openPanel((e) => insertEmoji(input, e), "compose");
  });
  const sync = () => {
    btn.hidden = input.hidden || input.disabled;
    if (btn.hidden) closePanel();
  };
  new MutationObserver(sync).observe(input, { attributes: true, attributeFilter: ["hidden", "disabled"] });
  sync();
}

function init(): void {
  ensureStyles();
  const messagesEl = document.getElementById("messages");
  if (!messagesEl) return;
  initComposer();
  document.addEventListener("pointerdown", (ev) => {
    if (!panel) return;
    const t = ev.target as Node;
    if (panel.contains(t) || (t as Element).closest?.("#emoji-btn") || (t as Element).closest?.(".react-picker")) return;
    closePanel();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") {
      closePanel();
      closePicker();
    }
  });
  let row: HTMLElement | null = null;
  let id = "";
  let sx = 0, sy = 0, dx = 0, moved = false, long = false;
  let timer = 0;
  const reset = () => {
    window.clearTimeout(timer);
    if (row) row.style.transform = "";
    row = null;
    id = "";
    long = false;
  };
  window.addEventListener("pointermove", (e) => {
    if (!row) return;
    const mx = e.clientX - sx, my = e.clientY - sy;
    if (Math.abs(mx) > 6 || Math.abs(my) > 6) moved = true;
    if (!moved) return;
    window.clearTimeout(timer);
    if (Math.abs(my) > Math.abs(mx)) { row.style.transform = ""; return; }
    dx = Math.max(-64, Math.min(64, mx));
    row.style.transform = `translateX(${dx}px)`;
  });
  window.addEventListener("pointerup", () => {
    if (!row) return;
    const wasLong = long, rid = id;
    row.style.transform = "";
    window.clearTimeout(timer);
    row = null;
    id = "";
    long = false;
    if (!wasLong && Math.abs(dx) >= 48) api()?.reply(rid);
  });
  window.addEventListener("pointercancel", reset);
  messagesEl.addEventListener("pointerdown", (ev: PointerEvent) => {
    if (ev.button && ev.button !== 0) return;
    const target = ev.target as Element;
    if (target.closest("button,a,.react-picker")) return;
    const r = target.closest<HTMLElement>(".msg-row");
    const mid = r?.dataset.msgId || "";
    const m = mid ? api()?.get(mid) : null;
    if (!r || !m || !m.id || !m.text) return;
    closePicker();
    closePanel();
    reset();
    row = r;
    id = mid;
    sx = ev.clientX;
    sy = ev.clientY;
    dx = 0;
    moved = false;
    long = false;
    timer = window.setTimeout(() => {
      if (moved || !row) return;
      long = true;
      openPicker(row, id);
    }, 450);
  });
  messagesEl.addEventListener("dblclick", (ev) => {
    const r = (ev.target as Element).closest<HTMLElement>(".msg-row");
    const mid = r?.dataset.msgId || "";
    const m = mid ? api()?.get(mid) : null;
    if (!r || !m || !m.id || !m.text) return;
    if (pickerFor === mid) closePicker();
    else openPicker(r, mid);
  });
}
init();
