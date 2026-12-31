type Msg = { id?: string; text?: string; me: boolean };
type Api = {
  get(id: string): Msg | null;
  reply(id: string): void;
  react(id: string, emoji: string): void;
};
const api = () => (window as any).KahalChatUI as Api | undefined;
const REACTIONS = ["👍", "❤️", "😂", "😮", "😢", "🙏"];
let picker: HTMLElement | null = null;
let pickerFor = "";

function closePicker(): void {
  if (picker) picker.remove();
  picker = null;
  pickerFor = "";
}
function openPicker(row: HTMLElement, id: string): void {
  closePicker();
  const el = document.createElement("div");
  el.className = "react-picker";
  el.setAttribute("role", "group");
  el.setAttribute("aria-label", "React");
  for (const emoji of REACTIONS) {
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
  row.appendChild(el);
  picker = el;
  pickerFor = id;
}

function init(): void {
  const messagesEl = document.getElementById("messages");
  if (!messagesEl) return;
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
