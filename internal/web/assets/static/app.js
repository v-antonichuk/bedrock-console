// Refreshes <main> in place every data-refresh seconds while the tab is visible.
'use strict';

(function () {
  const main = document.getElementById('main');
  const seconds = Number(main && main.dataset.refresh);
  if (!seconds) {
    return;
  }
  async function refresh() {
    if (document.hidden) {
      return;
    }
    try {
      const resp = await fetch(location.href, { credentials: 'same-origin', cache: 'no-store' });
      if (resp.redirected && new URL(resp.url).pathname === '/login') {
        location.assign('/login');
        return;
      }
      if (!resp.ok) {
        return;
      }
      const doc = new DOMParser().parseFromString(await resp.text(), 'text/html');
      const fresh = doc.getElementById('main');
      if (fresh) {
        main.replaceChildren(...fresh.childNodes);
      }
    } catch (err) {
      console.warn('[console] refresh failed, keeping the current view', err);
    }
  }
  setInterval(refresh, seconds * 1000);
})();
