type Msg = { id?: string; text?: string; me: boolean };
type Api = {
  get(id: string): Msg | null;
  reply(id: string): void;
  react(id: string, emoji: string): void;
  sendSticker?(id: string): void;
};
const api = () => (window as any).KahalChatUI as Api | undefined;
function tr(key: string, fallback: string): string {
  const dict = ((window as any).KAHAL_I18N || {}) as Record<string, Record<string, string>>;
  const l = (document.documentElement.lang || "en").slice(0, 2).toLowerCase();
  return dict[l]?.[key] ?? dict.en?.[key] ?? fallback;
}
const QUICK = ["👍", "❤️", "😂", "😮", "😢", "🙏"];
const STICKERS = ["1f602", "1f979", "1f62d", "1f92f", "1f440", "1f525", "1f44c", "1f91d", "1f64f", "1f970", "1f60e", "1fae1", "1faf6", "1f973", "1f634", "1f914", "1f480", "1f60d"];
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
  l.href = "/static/chatui.css?v=0.4.60";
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
  const sb = document.getElementById("sticker-btn");
  if (sb) sb.setAttribute("aria-expanded", "false");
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
function openStickerPanel(): void {
  closePanel();
  const composer = document.querySelector(".composer");
  if (!composer) return;
  const p = document.createElement("div");
  p.className = "emoji-panel sticker-panel";
  p.dataset.mode = "stickers";
  p.setAttribute("role", "dialog");
  p.setAttribute("aria-label", tr("sticker.title", "Stickers"));
  const head = document.createElement("div");
  head.className = "sticker-head";
  head.textContent = tr("sticker.title", "Stickers");
  const grid = document.createElement("div");
  grid.className = "sticker-grid";
  for (const id of STICKERS) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "sticker-pick";
    b.title = tr("sticker.send", "Send sticker");
    b.setAttribute("aria-label", tr("sticker.send", "Send sticker"));
    const img = document.createElement("img");
    img.src = "/static/stickers/" + id + ".svg";
    img.alt = "";
    img.width = 44;
    img.height = 44;
    img.draggable = false;
    b.appendChild(img);
    b.addEventListener("click", (ev) => {
      ev.stopPropagation();
      api()?.sendSticker?.(id);
      closePanel();
    });
    grid.appendChild(b);
  }
  const mine = document.createElement("div");
  mine.className = "sticker-mine";
  const ks = (window as any).KahalStickers;
  if (ks?.mountTray) ks.mountTray(mine, () => closePanel());
  p.append(mine, head, grid);
  composer.prepend(p);
  panel = p;
  const sb = document.getElementById("sticker-btn");
  if (sb) sb.setAttribute("aria-expanded", "true");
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
  const sbtn = document.createElement("button");
  sbtn.id = "sticker-btn";
  sbtn.type = "button";
  sbtn.className = "mic-btn sticker-btn";
  sbtn.title = tr("sticker.title", "Stickers");
  sbtn.setAttribute("aria-label", tr("sticker.title", "Stickers"));
  sbtn.setAttribute("aria-expanded", "false");
  sbtn.innerHTML = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 4h16v11l-5 5H4V4Z"/><path d="m15 20v-5h5"/></svg>';
  row.insertBefore(sbtn, document.getElementById("mic-btn") || send);
  sbtn.addEventListener("click", (ev) => {
    ev.stopPropagation();
    if (panel && panel.dataset.mode === "stickers") {
      closePanel();
      return;
    }
    openStickerPanel();
  });
  const sync = () => {
    btn.hidden = input.hidden || input.disabled;
    sbtn.hidden = input.hidden || input.disabled;
    if (btn.hidden || sbtn.hidden) closePanel();
  };
  new MutationObserver(sync).observe(input, { attributes: true, attributeFilter: ["hidden", "disabled"] });
  sync();
}

function initAgeGate(): void {
  const KEY = "kahal.age18";
  let stored = false;
  try { stored = sessionStorage.getItem(KEY) === "1"; } catch { /* private mode */ }
  if (stored) return;
  const box = document.createElement("div");
  box.className = "age-modal";
  box.hidden = true;
  box.setAttribute("role", "dialog");
  box.setAttribute("aria-modal", "true");
  const card = document.createElement("div");
  card.className = "age-box";
  const title = document.createElement("h2");
  title.className = "age-title";
  title.textContent = tr("age.title", "Are you 18 or older?");
  const copy = document.createElement("p");
  copy.className = "age-copy";
  copy.textContent = tr("age.copy", "This is an adults-only space. You must be 18 or older to chat.");
  const actions = document.createElement("div");
  actions.className = "age-actions";
  const no = document.createElement("button");
  no.type = "button";
  no.className = "quiet";
  no.textContent = tr("age.no", "No, I'm under 18");
  const yes = document.createElement("button");
  yes.type = "button";
  yes.className = "primary";
  yes.textContent = tr("age.yes", "Yes, I'm 18+");
  let pending: HTMLButtonElement | null = null;
  const close = () => {
    box.hidden = true;
    if (pending) pending.focus();
  };
  const onKey = (ev: KeyboardEvent) => {
    if (ev.key === "Escape" && !box.hidden) close();
  };
  const handler = (ev: MouseEvent) => {
    const target = (ev.target as Element | null)?.closest?.(".mode-start, #start, #video-start") as HTMLButtonElement | null;
    if (!target || target.disabled) return;
    let done = false;
    try { done = sessionStorage.getItem(KEY) === "1"; } catch { /* ignore */ }
    if (done) return;
    ev.preventDefault();
    ev.stopImmediatePropagation();
    pending = target;
    box.hidden = false;
    yes.focus();
  };
  no.addEventListener("click", close);
  yes.addEventListener("click", () => {
    try { sessionStorage.setItem(KEY, "1"); } catch { /* ignore */ }
    box.hidden = true;
    document.removeEventListener("click", handler, true);
    document.removeEventListener("keydown", onKey);
    const target = pending;
    pending = null;
    if (target) target.click();
  });
  actions.append(yes, no);
  card.append(title, copy, actions);
  box.appendChild(card);
  document.body.appendChild(box);
  document.addEventListener("click", handler, true);
  document.addEventListener("keydown", onKey);
}

function initModeSwitch(): void {
  const actions = document.querySelector(".hero-actions");
  if (!actions || document.getElementById("mode-start")) return;
  type Mode = "text" | "voice" | "video";
  let current: Mode = "text";
  const sw = document.createElement("div");
  sw.className = "mode-switch";
  sw.setAttribute("role", "tablist");
  sw.setAttribute("aria-label", tr("mode.label", "Chat mode"));
  const slider = document.createElement("span");
  slider.className = "mode-slider";
  slider.setAttribute("aria-hidden", "true");
  sw.appendChild(slider);
  const modes: [Mode, string, string][] = [
    ["text", tr("mode.text", "Text"), tr("mode.start_text", "Start text chat")],
    ["voice", tr("mode.voice", "Voice"), tr("mode.start_voice", "Start voice call")],
    ["video", tr("mode.video", "Video"), tr("mode.start_video", "Start video chat")],
  ];
  const buttons: HTMLButtonElement[] = [];
  const start = document.createElement("button");
  start.type = "button";
  start.className = "primary mode-start";
  start.id = "mode-start";
  const updateSlider = (): void => {
    const visible = buttons.filter((b) => !b.hidden);
    const n = Math.max(visible.length, 1);
    const i = Math.max(0, visible.findIndex((b) => b.dataset.mode === current));
    sw.style.setProperty("--mode-count", String(n));
    slider.style.transform = `translateX(${i * 100}%)`;
  };
  const select = (m: Mode): void => {
    current = m;
    const i = modes.findIndex((x) => x[0] === m);
    buttons.forEach((b) => {
      const on = b.dataset.mode === m;
      b.setAttribute("aria-selected", String(on));
      b.tabIndex = on ? 0 : -1;
    });
    updateSlider();
    start.textContent = modes[i][2];
  };
  for (const [m, label] of modes) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "mode-opt";
    b.dataset.mode = m;
    b.setAttribute("role", "tab");
    b.textContent = label;
    b.addEventListener("click", () => select(m));
    sw.appendChild(b);
    buttons.push(b);
  }
  sw.addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowRight" && ev.key !== "ArrowLeft") return;
    ev.preventDefault();
    const i = modes.findIndex((x) => x[0] === current);
    const next = (i + (ev.key === "ArrowRight" ? 1 : modes.length - 1)) % modes.length;
    const cand = buttons[next];
    if (cand && !cand.hidden && !cand.disabled) { select(modes[next][0]); cand.focus(); }
  });
  start.addEventListener("click", () => {
    const srcId = current === "text" ? "start" : current === "voice" ? "voice-start" : "video-start";
    const src = document.getElementById(srcId) as HTMLButtonElement | null;
    if (src && !src.disabled) src.click();
  });
  actions.append(sw, start);
  select("text");
  const sources = actions.querySelector(".mode-sources");
  const sync = (): void => {
    const vsrc = document.getElementById("video-start") as HTMLButtonElement | null;
    const vb = buttons.find((b) => b.dataset.mode === "video");
    if (!vb) return;
    vb.hidden = !vsrc || vsrc.hidden;
    vb.disabled = !vsrc || vsrc.disabled;
    if (vsrc?.title) vb.title = vsrc.title;
    else vb.removeAttribute("title");
    if (current === "video" && vb.disabled) select("text");
    updateSlider();
  };
  if (sources && typeof MutationObserver !== "undefined") {
    new MutationObserver(sync).observe(sources, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled", "hidden", "title"] });
  }
  sync();
}

function init(): void {
  ensureStyles();
  const messagesEl = document.getElementById("messages");
  if (!messagesEl) return;
  initAgeGate();
  initModeSwitch();
  initComposer();
  document.addEventListener("pointerdown", (ev) => {
    if (!panel) return;
    const t = ev.target as Node;
    if (panel.contains(t) || (t as Element).closest?.("#emoji-btn") || (t as Element).closest?.("#sticker-btn") || (t as Element).closest?.(".react-picker")) return;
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
function initPrefs(): void {
  if (document.getElementById("prefs")) return;
  const hero = document.querySelector<HTMLElement>(".hero");
  const note = document.getElementById("landing-note");
  if (!hero || !note) return;
  let tag = "";
  let lang = "";
  const tags: [string, string][] = [["", "Anyone"], ["tech", "Tech"], ["music", "Music"], ["football", "Football"], ["faith", "Faith"], ["study", "Study"]];
  const langs: [string, string][] = [["", "Any language"], ["en", "English"], ["sw", "Kiswahili"], ["fr", "Français"]];
  const wrap = document.createElement("div");
  wrap.id = "prefs";
  wrap.className = "prefs";
  const toggle = document.createElement("button");
  toggle.id = "prefs-toggle";
  toggle.type = "button";
  toggle.className = "prefs-toggle";
  toggle.setAttribute("aria-expanded", "false");
  const panel = document.createElement("div");
  panel.id = "prefs-panel";
  panel.className = "prefs-panel";
  panel.hidden = true;
  const summary = () => {
    const bits: string[] = [];
    if (tag) bits.push(tags.find((x) => x[0] === tag)?.[1] || tag);
    if (lang) bits.push(langs.find((x) => x[0] === lang)?.[1] || lang);
    toggle.textContent = bits.length ? "Match: " + bits.join(" · ") : "Match preferences";
  };
  const makeRow = (label: string, items: [string, string][], get: () => string, set: (v: string) => void) => {
    const row = document.createElement("div");
    row.className = "prefs-row";
    const l = document.createElement("span");
    l.className = "prefs-label";
    l.textContent = label;
    const group = document.createElement("div");
    group.className = "prefs-options";
    const btns: HTMLButtonElement[] = [];
    for (const [value, text] of items) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "prefs-opt";
      b.textContent = text;
      b.dataset.value = value;
      b.classList.toggle("on", value === get());
      b.addEventListener("click", () => {
        set(value);
        for (const x of btns) x.classList.toggle("on", x.dataset.value === get());
        summary();
      });
      btns.push(b);
      group.appendChild(b);
    }
    row.append(l, group);
    return row;
  };
  panel.append(
    makeRow("Talk about", tags, () => tag, (v) => { tag = v; }),
    makeRow("Language", langs, () => lang, (v) => { lang = v; }),
  );
  wrap.append(toggle, panel);
  hero.insertBefore(wrap, note);
  summary();
  toggle.addEventListener("click", (ev) => {
    ev.stopPropagation();
    const open = panel.hidden;
    panel.hidden = !open;
    toggle.setAttribute("aria-expanded", String(open));
  });
  document.addEventListener("pointerdown", (ev) => {
    if (panel.hidden) return;
    const target = ev.target as Node;
    if (!wrap.contains(target)) {
      panel.hidden = true;
      toggle.setAttribute("aria-expanded", "false");
    }
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && !panel.hidden) {
      panel.hidden = true;
      toggle.setAttribute("aria-expanded", "false");
    }
  });
  (window as any).KahalPrefs = { get: () => ({ tag, lang }) };
}

init();
