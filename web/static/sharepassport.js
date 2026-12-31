// Loaded on first share click; kept out of the app shell budget.
function roundedRect(ctx, x, y, w, h, r) {
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + w, y, x + w, y + h, r);
  ctx.arcTo(x + w, y + h, x, y + h, r);
  ctx.arcTo(x, y + h, x, y, r);
  ctx.arcTo(x, y, x + w, y, r);
  ctx.closePath();
}

function fmtDuration(sec) {
  const s = Math.max(0, Math.round(sec));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
}

window.KahalSharePassport = async function(passport, t, showToast) {

  try {
    const dark = window.matchMedia("(prefers-color-scheme: dark)").matches;
    const canvas = document.createElement("canvas");
    canvas.width = 1200;
    canvas.height = 630;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    const bg = dark ? "#000000" : "#FFFFFF";
    const card = dark ? "#0F0F11" : "#F5F5F7";
    const fg = dark ? "#FFFFFF" : "#111111";
    const muted = dark ? "#8E8E93" : "#6E6E73";
    const blue = dark ? "#0A84FF" : "#007AFF";
    const border = dark ? "#222225" : "#E5E5EA";
    ctx.fillStyle = bg; ctx.fillRect(0, 0, 1200, 630);
    ctx.fillStyle = card; roundedRect(ctx, 60, 60, 1080, 510, 36); ctx.fill();
    ctx.strokeStyle = border; ctx.lineWidth = 2; ctx.stroke();
    ctx.fillStyle = fg;
    ctx.font = "800 74px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.", 110, 170);
    ctx.font = "700 42px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText(t("passport.my_passport"), 110, 245);
    ctx.font = "600 30px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    const stats = [
      [t("passport.strangers_met"), String(passport.total)],
      [t("passport.countries"), String(Object.keys(passport.countries).length)],
      [t("passport.farthest_km"), String(Math.round(passport.farthest))],
      [t("passport.longest_chat"), fmtDuration(passport.longestSec)],
    ];
    stats.forEach(([label, value], i) => {
      const x = 110 + i * 250;
      ctx.fillStyle = fg; ctx.font = "800 58px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(value, x, 355);
      ctx.fillStyle = muted; ctx.font = "600 22px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
      ctx.fillText(label, x, 392);
    });
    ctx.fillStyle = blue; ctx.font = "700 28px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText("kahal.space", 110, 500);
    ctx.fillStyle = muted; ctx.font = "600 24px Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif";
    ctx.fillText(t("passport.card_tagline"), 315, 500);
    const blob = await new Promise((resolve) => canvas.toBlob(resolve, "image/png"));
    if (!blob) return;
    const file = new File([blob], "kahal-passport.png", { type: "image/png" });
    const nav = navigator;
    if (typeof nav.share === "function" && typeof nav.canShare === "function" && nav.canShare({ files: [file] })) {
      try { await nav.share({ files: [file], title: t("passport.share_title"), text: t("passport.share_text") }); return; } catch { /* user cancelled or unsupported */ }
    }
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url; a.download = "kahal-passport.png"; a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 5000);
  } catch {
    showToast(t("toast.share_card_failed"));
  }

};
