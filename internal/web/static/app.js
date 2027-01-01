(function () {
  function applyDirection(form, clearResult) {
    var select = form.querySelector('select[name="direction"]');
    if (!select) return;
    var value = select.value === "gl_to_gh" ? "gl_to_gh" : "gh_to_gl";
    form.setAttribute("data-direction", value);
    form.querySelectorAll("[data-dir]").forEach(function (el) {
      if (el.getAttribute("data-dir") === value) {
        el.removeAttribute("hidden");
      } else {
        el.setAttribute("hidden", "");
      }
    });
    if (clearResult) {
      var result = form.querySelector("#test-result");
      if (result) result.innerHTML = "";
    }
  }

  document.addEventListener("change", function (event) {
    if (event.target && event.target.matches && event.target.matches('select[name="direction"]')) {
      var form = event.target.closest("form");
      if (form) applyDirection(form, true);
    }
  });

  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("form").forEach(function (form) {
      if (form.querySelector('select[name="direction"]')) {
        applyDirection(form, false);
      }
    });
  });

  document.addEventListener("submit", function (event) {
    var form = event.target;
    if (!(form instanceof HTMLFormElement)) return;
    var message = form.getAttribute("data-confirm");
    if (message && !window.confirm(message)) {
      event.preventDefault();
    }
  });
})();
