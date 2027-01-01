const KEY = "kahal.theme";
const THEMES = ["midnight", "daylight", "forest", "ocean", "dusk", "sand"] as const;
const META: Record<string, string> = {
  midnight: "#000000",
  daylight: "#ffffff",
  forest: "#06100c",
  ocean: "#04101a",
  dusk: "#100818",
  sand: "#fbf7f0",
};
function valid(t: string | undefined | null): t is string {
  return !!t && (THEMES as readonly string[]).includes(t);
}
function current(): string {
  const t = document.documentElement.dataset.theme;
  return valid(t) ? t : "midnight";
}
function apply(name: string, save = true): void {
  const t = valid(name) ? name : "midnight";
  document.documentElement.dataset.theme = t;
  document.documentElement.style.colorScheme = t === "daylight" || t === "sand" ? "light" : "dark";
  const m = document.querySelector('meta[name="theme-color"]') as HTMLMetaElement | null;
  if (m && META[t]) m.content = META[t];
  const menu = document.getElementById("theme-menu");
  menu?.querySelectorAll<HTMLButtonElement>("[data-theme-choice]").forEach((b) => {
    b.setAttribute("aria-selected", String(b.dataset.themeChoice === t));
  });
  try { if (save) localStorage.setItem(KEY, t); } catch {}
}
function initTheme(): void {
  const btn = document.getElementById("theme-btn");
  const menu = document.getElementById("theme-menu");
  if (btn && menu) {
    const close = (): void => {
      menu.hidden = true;
      btn.setAttribute("aria-expanded", "false");
    };
    btn.addEventListener("click", (ev) => {
      ev.stopPropagation();
      const open = menu.hidden;
      menu.hidden = !open;
      btn.setAttribute("aria-expanded", String(open));
    });
    menu.querySelectorAll<HTMLButtonElement>("[data-theme-choice]").forEach((b) => {
      b.addEventListener("click", () => {
        apply(b.dataset.themeChoice || "midnight");
        close();
      });
    });
    document.addEventListener("click", (ev) => {
      if (!menu.hidden && !(ev.target as Element)?.closest?.(".theme-wrap")) close();
    });
    document.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") close();
    });
  }
  apply(current(), false);
}
initTheme();
(window as any).KahalTheme = { apply, current, THEMES };
