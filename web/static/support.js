(() => {
  const T = window.KAHAL_I18N || {};
  const codes = ["en", "es", "pt", "fr", "de", "ja", "ar", "zh"];
  let lang = "en";
  let saved = false;
  try {
    const value = localStorage.getItem("kahal.lang");
    if (value && codes.includes(value)) {
      lang = value;
      saved = true;
    }
  } catch { /* ignore */ }
  if (!saved) {
    const candidates = Array.isArray(navigator.languages) && navigator.languages.length ? navigator.languages : [navigator.language];
    for (const raw of candidates) {
      const code = String(raw || "").toLowerCase().split("-")[0];
      if (codes.includes(code)) {
        lang = code;
        break;
      }
    }
  }
  const t = (key) => (T[lang] && T[lang][key]) || (T.en && T.en[key]) || key;
  document.documentElement.lang = lang;
  document.documentElement.dir = lang === "ar" ? "rtl" : "ltr";
  document.title = t("support.title");
  const desc = document.querySelector('meta[name="description"]');
  if (desc) desc.setAttribute("content", t("support.intro"));
  document.querySelectorAll("[data-i18n]").forEach((el) => {
    const key = el.getAttribute("data-i18n");
    if (key) el.textContent = t(key);
  });
})();
