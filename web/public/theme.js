// Runs before the page paints, so nobody sees the wrong theme flash. It's a file because
// the Content-Security-Policy forbids inline scripts. web/src/lib/theme.ts is the other
// half, and uses the same storage key.
(function () {
  var query = window.matchMedia("(prefers-color-scheme: dark)");

  function apply() {
    var choice = null;
    try {
      choice = localStorage.getItem("dextro.theme");
    } catch {
      // Storage can be refused. The system's preference still works.
    }
    var dark = choice === "dark" || (choice !== "light" && query.matches);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
  }

  // The browser's bar, and an installed app's, takes the page's ground colour. The two
  // match --background in web/src/theme.css. theme.ts changes the theme too, so this
  // follows the attribute rather than either of them.
  function paintBar() {
    var meta = document.querySelector('meta[name="theme-color"]');
    if (meta) {
      meta.setAttribute("content", document.documentElement.dataset.theme === "dark" ? "#000000" : "#f2f2f2");
    }
  }

  apply();
  query.addEventListener("change", apply);
  paintBar();
  new MutationObserver(paintBar).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
})();
