// Before the first paint, so that the colors don't flash. src/lib/preferences.js changes them.
(function () {
  var theme = "auto", accent = "default", light = "white", dark = "dark";
  try {
    theme = localStorage.getItem("gitness.theme") || theme;
    accent = localStorage.getItem("gitness.accent") || accent;
    light = localStorage.getItem("gitness.code") || light;
    dark = localStorage.getItem("gitness.codeDark") || dark;
  } catch (e) {}
  if (theme === "auto") theme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  var root = document.documentElement.dataset;
  root.theme = theme;
  root.accent = accent;
  root.code = theme === "dark" ? dark : light;
})();
