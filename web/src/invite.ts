import qrcode from "./vendor/qrcode-generator.js";

type Mode = "text" | "voice" | "video";

type Host = {
  t: (key: string) => string;
  tReplace: (key: string, values: Record<string, string | number>) => string;
  toast: (text: string, ms?: number) => void;
  wsSend: (obj: unknown) => boolean;
  ensureWS: () => Promise<boolean>;
  prepare: (mode: string) => Promise<boolean>;
  goHome: () => void;
};

type HostRoom = {
  token: string;
  mode: Mode;
  public: boolean;
  name: string;
  waiting: number;
  policy: "random" | "first";
  expiresAt: string;
};

type GuestState = {
  token: string;
  mode: Mode;
  public: boolean;
  name: string;
  waiting: number;
};

let host: Host | null = null;
let root: HTMLElement | null = null;
let hostRoom: HostRoom | null = null;
let guest: GuestState | null = null;
let joinToken = "";
let joinInfo: { mode: Mode; public: boolean; name: string; waiting: number } | null = null;
let createMode: Mode = "text";
let createPublic = false;
let creating = false;
let joining = false;
let createBtn: HTMLButtonElement | null = null;

const el = <T extends HTMLElement>(tag: string, cls = "", text = ""): T => {
  const node = document.createElement(tag) as T;
  if (cls) node.className = cls;
  if (text) node.textContent = text;
  return node;
};
const tr = (key: string, fallback: string): string => (host && host.t(key) !== key ? host.t(key) : fallback);
const trf = (key: string, fallback: string, values: Record<string, string | number>): string => {
  const raw = tr(key, fallback);
  let out = raw;
  for (const [k, v] of Object.entries(values)) out = out.replace(`{${k}}`, String(v));
  return out;
};
const modeLabel = (mode: string): string => {
  if (mode === "video") return tr("mode.video", "Video");
  if (mode === "voice") return tr("mode.voice", "Voice");
  return tr("mode.text", "Text");
};
const inviteUrl = (token: string): string => `${location.origin}/j/${encodeURIComponent(token)}`;
const copyText = async (text: string): Promise<void> => {
  try {
    await navigator.clipboard.writeText(text);
    host?.toast(tr("invite.copied", "Link copied"));
  } catch {
    try {
      const ta = document.createElement("textarea");
      ta.value = text;
      ta.setAttribute("readonly", "true");
      ta.style.position = "fixed";
      ta.style.opacity = "0";
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
      host?.toast(tr("invite.copied", "Link copied"));
    } catch {
      host?.toast(text);
    }
  }
};

function ensureRoot(): HTMLElement {
  if (root) return root;
  root = document.getElementById("invite-root");
  if (!root) {
    root = document.createElement("div");
    root.id = "invite-root";
    root.className = "invite-root";
    root.hidden = true;
    document.body.appendChild(root);
  }
  return root;
}

function closeRoot(): void {
  if (root) {
    root.hidden = true;
    root.textContent = "";
  }
  document.documentElement.classList.remove("invite-mode");
}

function overlayCard(kicker: string, title: string, copy: string): { card: HTMLElement; body: HTMLElement } {
  const r = ensureRoot();
  r.hidden = false;
  r.textContent = "";
  const card = el("section", "invite-card");
  card.setAttribute("role", "dialog");
  card.setAttribute("aria-modal", "true");
  const head = el("div", "invite-head");
  const k = el("div", "invite-kicker", kicker);
  const h = el("h2", "invite-title", title);
  head.append(k, h);
  const body = el("div", "invite-body");
  const p = el("p", "invite-copy", copy);
  body.appendChild(p);
  card.append(head, body);
  r.appendChild(card);
  return { card, body };
}

function segmented(items: { value: string; label: string }[], current: string, onPick: (v: string) => void): HTMLElement {
  const wrap = el("div", "invite-seg");
  wrap.setAttribute("role", "tablist");
  const buttons: HTMLButtonElement[] = [];
  const sync = () => {
    for (const b of buttons) {
      const on = b.dataset.value === current;
      b.setAttribute("aria-selected", String(on));
      b.classList.toggle("on", on);
    }
  };
  for (const item of items) {
    const b = el<HTMLButtonElement>("button", "invite-seg-btn", item.label);
    b.type = "button";
    b.dataset.value = item.value;
    b.setAttribute("role", "tab");
    b.addEventListener("click", () => { current = item.value; onPick(item.value); sync(); });
    buttons.push(b);
    wrap.appendChild(b);
  }
  sync();
  return wrap;
}

function showCreate(): void {
  if (!host) return;
  if (hostRoom) { showLobby(); return; }
  createMode = "text";
  createPublic = false;
  creating = false;
  const { card, body } = overlayCard(
    tr("invite.kicker", "Invite"),
    tr("invite.title", "Share a chat link"),
    tr("invite.copy", "Friends join you directly. Or open a fan queue and pick who to meet."),
  );
  const modeWrap = el("div", "invite-field");
  modeWrap.appendChild(el("div", "invite-label", tr("invite.mode", "Mode")));
  const modeSeg = segmented(
    [
      { value: "text", label: modeLabel("text") },
      { value: "voice", label: modeLabel("voice") },
      { value: "video", label: modeLabel("video") },
    ],
    createMode,
    (v) => { createMode = v as Mode; refreshType(); },
  );
  modeWrap.appendChild(modeSeg);

  const typeWrap = el("div", "invite-types");
  const friendBtn = el<HTMLButtonElement>("button", "invite-type");
  const fansBtn = el<HTMLButtonElement>("button", "invite-type");
  friendBtn.type = "button";
  fansBtn.type = "button";
  friendBtn.innerHTML = `<b>${tr("invite.friend", "Friend link")}</b><span>${tr("invite.friend_hint", "One person joins you directly. The link works once.")}</span>`;
  fansBtn.innerHTML = `<b>${tr("invite.fans", "Fan queue")}</b><span>${tr("invite.fans_hint", "People wait in a queue. You pick randomly or first in line.")}</span>`;
  const nameWrap = el("div", "invite-field invite-name-wrap");
  nameWrap.appendChild(el("div", "invite-label", tr("invite.name", "Display name (optional)")));
  const nameInput = el<HTMLInputElement>("input", "invite-input");
  nameInput.maxLength = 32;
  nameInput.placeholder = tr("invite.name_ph", "Host name");
  nameInput.autocomplete = "off";
  nameWrap.appendChild(nameInput);
  const refreshType = () => {
    friendBtn.classList.toggle("on", !createPublic);
    fansBtn.classList.toggle("on", createPublic);
    friendBtn.setAttribute("aria-pressed", String(!createPublic));
    fansBtn.setAttribute("aria-pressed", String(createPublic));
    nameWrap.hidden = !createPublic;
  };
  friendBtn.addEventListener("click", () => { createPublic = false; refreshType(); });
  fansBtn.addEventListener("click", () => { createPublic = true; refreshType(); });
  refreshType();
  typeWrap.append(friendBtn, fansBtn);

  const actions = el("div", "invite-actions");
  const cancel = el<HTMLButtonElement>("button", "invite-btn ghost", tr("invite.cancel", "Cancel"));
  cancel.type = "button";
  cancel.addEventListener("click", closeRoot);
  const go = el<HTMLButtonElement>("button", "invite-btn primary", tr("invite.create", "Create link"));
  go.type = "button";
  createBtn = go;
  go.addEventListener("click", () => void createRoom(go, nameInput.value));
  actions.append(cancel, go);
  body.append(modeWrap, typeWrap, nameWrap);
  card.appendChild(actions);
  rFocus(modeSeg);
}

function rFocus(node: HTMLElement): void {
  const first = node.querySelector<HTMLElement>("button");
  if (first) first.focus();
}

async function createRoom(btn: HTMLButtonElement, name: string): Promise<void> {
  if (!host || creating) return;
  creating = true;
  btn.disabled = true;
  btn.textContent = tr("invite.creating", "Creating...");
  try {
    if (!(await host.prepare(createMode))) {
      showToastReset(btn, tr("invite.create", "Create link"));
      return;
    }
    if (!(await host.ensureWS())) {
      showToastReset(btn, tr("invite.create", "Create link"));
      host.toast(tr("invite.offline", "Could not connect right now."));
      return;
    }
    if (!host.wsSend({ type: "invite_create", mode: createMode, public: createPublic, name: name.trim() })) {
      showToastReset(btn, tr("invite.create", "Create link"));
      return;
    }
    creating = false;
    btn.disabled = false;
    btn.textContent = tr("invite.creating", "Creating...");
  } catch {
    showToastReset(btn, tr("invite.create", "Create link"));
  }
}

function showToastReset(btn: HTMLButtonElement, label: string): void {
  creating = false;
  joining = false;
  btn.disabled = false;
  btn.textContent = label;
}

function makeQrSvg(text: string): string {
  try {
    const qr = qrcode(0, "M");
    qr.addData(text, "Byte");
    qr.make();
    const n = qr.getModuleCount();
    const margin = 3;
    const size = n + margin * 2;
    let d = "";
    for (let r = 0; r < n; r++) {
      for (let c = 0; c < n; c++) {
        if (qr.isDark(r, c)) d += `M${c + margin} ${r + margin}h1v1h-1z`;
      }
    }
    return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${size} ${size}" aria-hidden="true" focusable="false" shape-rendering="crispEdges"><rect width="${size}" height="${size}" fill="#fff"/><path d="${d}" fill="#000"/></svg>`;
  } catch {
    return "";
  }
}

function showLobby(): void {
  if (!host || !hostRoom) return;
  const room = hostRoom;
  const isPublic = room.public;
  const { body } = overlayCard(
    tr("invite.kicker", "Invite"),
    isPublic ? tr("invite.fans_live_title", "Fan queue is live") : tr("invite.friend_live_title", "Private link is live"),
    isPublic
      ? tr("invite.fans_live", "Put this on your screen. Fans join the queue.")
      : tr("invite.friend_live", "Send this to one friend. It works once."),
  );
  const linkWrap = el("div", "invite-link");
  const input = el<HTMLInputElement>("input", "invite-input invite-link-input");
  input.readOnly = true;
  input.value = inviteUrl(room.token);
  input.setAttribute("aria-label", tr("invite.link", "Invite link"));
  input.addEventListener("focus", () => input.select());
  const copy = el<HTMLButtonElement>("button", "invite-btn", tr("invite.copy_link", "Copy link"));
  copy.type = "button";
  copy.addEventListener("click", () => void copyText(input.value));
  linkWrap.append(input, copy);
  body.appendChild(linkWrap);
  const qrSvg = makeQrSvg(input.value);
  if (qrSvg) {
    const qrWrap = el("div", "invite-qr");
    qrWrap.innerHTML = qrSvg;
    qrWrap.appendChild(el("span", "invite-qr-cap", tr("invite.scan", "Scan to join")));
    body.appendChild(qrWrap);
  }

  const status = el("p", "invite-status");
  body.appendChild(status);

  let nextBtn: HTMLButtonElement | null = null;
  let policy = room.policy;
  const sync = () => {
    const n = Math.max(0, Number(room.waiting) || 0);
    if (isPublic) {
      status.textContent = n === 0
        ? tr("invite.no_waiting", "No one waiting yet")
        : trf("invite.waiting_n", "{n} waiting", { n });
      if (nextBtn) nextBtn.disabled = n === 0 || joining;
    } else {
      status.textContent = tr("invite.friend_wait", "Waiting for your friend to open the link...");
    }
  };
  if (isPublic) {
    const policyRow = el("div", "invite-field");
    policyRow.appendChild(el("div", "invite-label", tr("invite.pick", "Pick order")));
    policyRow.appendChild(segmented(
      [
        { value: "random", label: tr("invite.random", "Random") },
        { value: "first", label: tr("invite.first", "First in line") },
      ],
      policy,
      (v) => { policy = v as "random" | "first"; if (hostRoom) hostRoom.policy = policy; },
    ));
    body.appendChild(policyRow);
  }

  const actions = el("div", "invite-actions");
  const stop = el<HTMLButtonElement>("button", "invite-btn ghost", tr("invite.stop", "Close room"));
  stop.type = "button";
  stop.addEventListener("click", () => {
    host?.wsSend({ type: "invite_close" });
    hostRoom = null;
    host?.goHome();
  });
  if (isPublic) {
    nextBtn = el<HTMLButtonElement>("button", "invite-btn primary", tr("invite.next", "Meet next fan"));
    nextBtn.type = "button";
    nextBtn.addEventListener("click", () => {
      if (!host || joining) return;
      joining = true;
      if (nextBtn) nextBtn.disabled = true;
      if (!host.wsSend({ type: "invite_next", policy })) {
        joining = false;
        if (nextBtn) nextBtn.disabled = false;
      }
    });
    actions.append(stop, nextBtn);
  } else {
    actions.appendChild(stop);
  }
  body.appendChild(actions);
  sync();
  (window as any).__inviteSync = sync;
  (window as any).__inviteNext = nextBtn;
}

function showJoin(): void {
  if (!host || !joinInfo) return;
  const info = joinInfo;
  const { body } = overlayCard(
    tr("invite.kicker", "Invite"),
    info.public
      ? trf("invite.join_fans_title", "Join {name}'s queue", { name: info.name || "Host" })
      : tr("invite.join_friend_title", "You're invited"),
    info.public
      ? tr("invite.join_fans_copy", "You are joining a fan queue. The host picks who to meet.")
      : tr("invite.join_friend_copy", "Someone shared a private chat link with you."),
  );
  const mode = el("div", "invite-mode-tag", modeLabel(info.mode));
  body.appendChild(mode);
  if (info.public) {
    body.appendChild(el("p", "invite-warning", tr("invite.join_note_live", "This host may be live or recording.")));
  }
  const actions = el("div", "invite-actions");
  const home = el<HTMLButtonElement>("button", "invite-btn ghost", tr("invite.home", "Go to Kahal"));
  home.type = "button";
  home.addEventListener("click", () => { window.location.assign("/"); });
  const go = el<HTMLButtonElement>("button", "invite-btn primary", tr("invite.join", "Join"));
  go.type = "button";
  go.addEventListener("click", () => void joinFlow(go));
  actions.append(home, go);
  body.appendChild(actions);
}

function ageOk(): boolean {
  try { return sessionStorage.getItem("kahal.age18") === "1"; } catch { return true; }
}

function askAge(onYes: () => void): void {
  const { body } = overlayCard(
    tr("age.title", "Are you 18 or older?"),
    tr("age.title", "Are you 18 or older?"),
    tr("age.copy", "This is an adults-only space. You must be 18 or older to chat."),
  );
  const actions = el("div", "invite-actions");
  const no = el<HTMLButtonElement>("button", "invite-btn ghost", tr("age.no", "No, I'm under 18"));
  no.type = "button";
  no.addEventListener("click", () => window.location.assign("/"));
  const yes = el<HTMLButtonElement>("button", "invite-btn primary", tr("age.yes", "Yes, I'm 18+"));
  yes.type = "button";
  yes.addEventListener("click", () => {
    try { sessionStorage.setItem("kahal.age18", "1"); } catch { /* ignore */ }
    onYes();
  });
  actions.append(no, yes);
  body.appendChild(actions);
}

async function joinFlow(btn: HTMLButtonElement): Promise<void> {
  if (!host || !joinInfo || joining) return;
  if (!ageOk()) {
    askAge(() => {
      showJoin();
      const next = root?.querySelector<HTMLButtonElement>(".invite-actions .invite-btn.primary");
      if (next) void joinFlow(next);
    });
    return;
  }
  joining = true;
  btn.disabled = true;
  btn.textContent = tr("invite.joining", "Joining...");
  try {
    if (!(await host.prepare(joinInfo.mode))) {
      showToastReset(btn, tr("invite.join", "Join"));
      return;
    }
    if (!(await host.ensureWS())) {
      showToastReset(btn, tr("invite.join", "Join"));
      host.toast(tr("invite.offline", "Could not connect right now."));
      return;
    }
    if (!host.wsSend({ type: "invite_join", token: joinToken })) {
      showToastReset(btn, tr("invite.join", "Join"));
      return;
    }
    // Keep the button busy until invite_waiting or matched arrives.
  } catch {
    showToastReset(btn, tr("invite.join", "Join"));
  }
}

function showWaiting(): void {
  if (!host || !guest) return;
  const g = guest;
  const { body } = overlayCard(
    tr("invite.kicker", "Invite"),
    g.public
      ? trf("invite.waiting_host", "Waiting for {name}...", { name: g.name || "Host" })
      : tr("invite.waiting_friend", "Waiting for your friend..."),
    tr("invite.queued", "You are in line. Keep this tab open."),
  );
  if (g.public) {
    body.appendChild(el("p", "invite-warning", tr("invite.join_note_live", "This host may be live or recording.")));
  }
  const actions = el("div", "invite-actions");
  const cancel = el<HTMLButtonElement>("button", "invite-btn ghost", tr("invite.cancel", "Cancel"));
  cancel.type = "button";
  cancel.addEventListener("click", () => { host?.goHome(); });
  actions.appendChild(cancel);
  body.appendChild(actions);
}

function showClosed(): void {
  if (!host) return;
  const { body } = overlayCard(
    tr("invite.kicker", "Invite"),
    tr("invite.closed_title", "Room ended"),
    tr("invite.closed_copy", "The host closed this room or the link expired."),
  );
  const actions = el("div", "invite-actions");
  const home = el<HTMLButtonElement>("button", "invite-btn primary", tr("invite.home", "Go to Kahal"));
  home.type = "button";
  home.addEventListener("click", () => { window.location.assign("/"); });
  actions.appendChild(home);
  body.appendChild(actions);
}

function showInvalid(): void {
  if (!host) return;
  const { body } = overlayCard(
    tr("invite.kicker", "Invite"),
    tr("invite.closed_title", "Room ended"),
    tr("invite.expired", "This link is not active anymore."),
  );
  const actions = el("div", "invite-actions");
  const home = el<HTMLButtonElement>("button", "invite-btn primary", tr("invite.home", "Go to Kahal"));
  home.type = "button";
  home.addEventListener("click", () => { window.location.assign("/"); });
  actions.appendChild(home);
  body.appendChild(actions);
}

async function openJoinPage(token: string): Promise<void> {
  joinToken = token;
  document.documentElement.classList.add("invite-mode");
  ensureRoot();
  try {
    const res = await fetch(`/api/invite/${encodeURIComponent(token)}`, { cache: "no-store" });
    if (!res.ok) { showInvalid(); return; }
    const data = await res.json();
    if (!data || (data.mode !== "text" && data.mode !== "voice" && data.mode !== "video")) {
      showInvalid();
      return;
    }
    joinInfo = {
      mode: data.mode,
      public: Boolean(data.public),
      name: typeof data.name === "string" ? data.name : "",
      waiting: Number(data.waiting) || 0,
    };
    resetJoiningState();
    showJoin();
  } catch {
    showInvalid();
  }
}

function resetJoiningState(): void {
  joining = false;
}

function handleFrame(msg: any): void {
  switch (msg?.type) {
    case "invite_created": {
      const room: HostRoom = {
        token: String(msg.token || ""),
        mode: (msg.mode === "voice" || msg.mode === "video" ? msg.mode : "text") as Mode,
        public: Boolean(msg.public),
        name: typeof msg.name === "string" ? msg.name : "",
        waiting: Number(msg.waiting) || 0,
        policy: hostRoom?.policy || "random",
        expiresAt: typeof msg.expires_at === "string" ? msg.expires_at : "",
      };
      if (!room.token) return;
      createBtn = null;
      hostRoom = room;
      showLobby();
      return;
    }
    case "invite_lobby": {
      const room: HostRoom = {
        token: String(msg.token || hostRoom?.token || ""),
        mode: (msg.mode === "voice" || msg.mode === "video" ? msg.mode : "text") as Mode,
        public: Boolean(msg.public),
        name: typeof msg.name === "string" ? msg.name : "",
        waiting: Number(msg.waiting) || 0,
        policy: hostRoom?.policy || "random",
        expiresAt: typeof msg.expires_at === "string" ? msg.expires_at : "",
      };
      if (!room.token) return;
      hostRoom = room;
      showLobby();
      return;
    }
    case "invite_queue": {
      if (hostRoom) {
        hostRoom.waiting = Number(msg.waiting) || 0;
        const sync = (window as any).__inviteSync as (() => void) | undefined;
        if (root && !root.hidden && sync) sync();
      }
      return;
    }
    case "invite_waiting": {
      guest = {
        token: joinToken,
        mode: (msg.mode === "voice" || msg.mode === "video" ? msg.mode : "text") as Mode,
        public: Boolean(msg.public),
        name: typeof msg.name === "string" ? msg.name : "",
        waiting: Number(msg.waiting) || 0,
      };
      showWaiting();
      return;
    }
    case "invite_closed": {
      const wasHost = Boolean(hostRoom) && !hostRoom?.public;
      const byHost = Boolean(msg.by_host);
      hostRoom = null;
      guest = null;
      joining = false;
      if (byHost) {
        window.location.assign("/");
        return;
      }
      if (wasHost) {
        // Private room closed after pairing; app handles the chat itself.
        closeRoot();
        return;
      }
      showClosed();
      return;
    }
  }
}

function onMatched(): void {
  joining = false;
  if (root) {
    root.hidden = true;
    root.textContent = "";
  }
  document.documentElement.classList.remove("invite-mode");
  if (hostRoom && !hostRoom.public) hostRoom = null;
  guest = null;
}

function onError(_message: string): void {
  creating = false;
  joining = false;
  if (createBtn) {
    createBtn.disabled = false;
    createBtn.textContent = tr("invite.create", "Create link");
  }
  const buttons = root?.querySelectorAll<HTMLButtonElement>(".invite-btn.primary") || [];
  buttons.forEach((b) => { b.disabled = false; });
  if (hostRoom) {
    const sync = (window as any).__inviteSync as (() => void) | undefined;
    if (sync) sync();
  }
  if (joinInfo && root && !root.hidden) {
    const joinBtn = root.querySelector<HTMLButtonElement>(".invite-actions .invite-btn.primary");
    if (joinBtn) { joinBtn.disabled = false; joinBtn.textContent = tr("invite.join", "Join"); }
  }
}

function initInvite(h: Host): void {
  host = h;
  ensureRoot();
  const open = document.getElementById("invite-open");
  if (open) open.addEventListener("click", (ev) => { ev.preventDefault(); showCreate(); });
  const m = location.pathname.match(/^\/j\/([A-Za-z0-9_-]{16,64})\/?$/);
  if (m) void openJoinPage(m[1]);
  return { handleFrame, onMatched, onError };
}

(window as any).KahalInvite = { initInvite, handleFrame, onMatched, onError };
