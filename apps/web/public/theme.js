// Opens in the theme chosen in Settings (dark until one is), before the
// first paint, so the page never flashes the other one. A file of its own because
// the console's Content-Security-Policy allows no inline script.
try {
  var t = (JSON.parse(localStorage.getItem("meshploy-theme") || "{}").state || {}).theme
  var dark = t === "light" ? false : t === "system" ? matchMedia("(prefers-color-scheme: dark)").matches : true
  document.documentElement.classList.toggle("dark", dark)
} catch (e) {}
