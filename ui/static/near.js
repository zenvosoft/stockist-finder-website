"use strict";
// Offers a search from the position of the visitor. The page works without it.
(() => {
  const button = document.getElementById("near");
  const text = document.getElementById("near-text");
  if (!button || !navigator.geolocation || !window.isSecureContext) return;
  button.hidden = false;
  button.addEventListener("click", () => {
    text.textContent = "Waiting for your browser…";
    navigator.geolocation.getCurrentPosition(
      (position) => {
        // Two decimals are about one kilometre. More does not leave the browser.
        const round = (value) => value.toFixed(2);
        const query = new URLSearchParams(new FormData(button.closest("main").querySelector("form.search")));
        query.delete("q");
        query.set("near", round(position.coords.latitude) + "," + round(position.coords.longitude));
        location.href = "/stores?" + query;
      },
      () => {
        text.textContent = "Your browser gave no position. Type your town or postcode instead.";
      },
      { maximumAge: 600000, timeout: 10000 },
    );
  });
})();
