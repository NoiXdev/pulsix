// The connect page's copy button: shown only when the browser can copy.
(function () {
  var button = document.getElementById("copy");
  var field = document.getElementById("connect-string");
  if (!button || !field || !navigator.clipboard) return;
  button.hidden = false;
  button.addEventListener("click", function () {
    navigator.clipboard.writeText(field.value).then(function () {
      button.textContent = button.getAttribute("data-copied");
    });
  });
  field.addEventListener("focus", function () { field.select(); });
})();
