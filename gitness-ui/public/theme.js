// Before the first paint, so that the dark mode doesn't flash.
(function () {
  var theme = "auto";
  try {
    theme = localStorage.getItem("gitness.theme") || theme;
  } catch (e) {}
  if (theme === "auto") theme = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  document.documentElement.dataset.theme = theme;
})();
