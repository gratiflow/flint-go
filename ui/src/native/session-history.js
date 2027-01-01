(() => {
  if (typeof document === 'undefined') return;
  const binding = document.querySelector('meta[name="flint-session-binding"]')?.content;
  const script = document.currentScript;
  // The independent session installs this script synchronously before Inertia.
  // Host login uses the module import only for same-document draft decisions.
  if (script ? !binding : binding) return;
  const base = document.querySelector('meta[name="flint-base-path"]')?.content;
  if (!script && !base) return;
  const scope = script ? new URL('./', script.src).pathname : base.replace(/\/$/, '') + '/';
  const formResponse = script?.hasAttribute('data-flint-history-form-response');
  // The TUS chunk is lazy. A login document still has to retire this mount's
  // private resume URLs and notify other tabs, without loading the transport.
  async function rotateUploads() {
    const storage = localStorage;
    const mount = encodeURIComponent(scope);
    const marker = 'flint:tus-session:' + mount;
    const token = binding || document.querySelector('meta[name="csrf-token"]')?.content;
    if (!token || !crypto.subtle) return;
    // Order documents at startup, independently of digest completion and
    // the owner suffix added by a concurrent upload in the previous login.
    // Reserve one fixed-width slot per mount. Its replacement never needs
    // more space, even after the first transfer fills the storage quota.
    const order = marker + ':order';
    const ticket = String(crypto.getRandomValues(new Uint32Array(2))).padStart(21, '0');
    try { storage.setItem(order, ticket); }
    catch {
      // If the reservation was lost, expire the uncoordinated login.
      storage.removeItem(marker);
      storage.setItem(order, ticket);
    }
    const value = (binding ? 'panel:' : 'host:') + token;
    const bytes = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value)).catch(() => {});
    if (!bytes || storage.getItem(order) !== ticket) return;
    const session = Array.from(new Uint8Array(bytes), byte => byte.toString(16).padStart(2, '0')).join('');
    // The first transfer may still be hashing, or only watching processing.
    // Signal a login change even when no upload URL has been saved yet.
    if (storage.getItem(marker)?.startsWith(session + ':')) return;
    try { storage.setItem(marker, session + ':'); }
    catch { storage.removeItem(marker); }
    const prefix = 'tus::flint-tus:' + mount + ':';
    for (let i = storage.length - 1; i >= 0; i--) {
      const key = storage.key(i);
      if (key?.startsWith(prefix) && !key.startsWith(prefix + session + ':')) storage.removeItem(key);
    }
  }
  // SDK consumers wait only for their own document, including a storage failure.
  window.__flintUploadReady = rotateUploads().catch(() => {});
  if (binding) {
    const session = 'flint:history-session:' + scope;
    try {
      if (sessionStorage.getItem(session) !== binding) {
        // Inertia core 3.8.0 keeps both values in tab storage. Rotation must
        // precede Inertia initialization, including on native login documents.
        sessionStorage.removeItem('historyKey');
        sessionStorage.removeItem('historyIv');
        sessionStorage.removeItem('flint:widget-return:' + scope);
        const prefix = 'flint:command-attempt:' + encodeURIComponent(scope) + ':';
        for (let i = sessionStorage.length - 1; i >= 0; i--) {
          const key = sessionStorage.key(i);
          if (key?.startsWith(prefix)) sessionStorage.removeItem(key);
        }
        sessionStorage.setItem(session, binding);
      }
    } catch {
      // History revalidates even when the browser blocks storage.
    }
  }

  const root = document.documentElement;

  function concealDocument() {
    root.style.setProperty('display', 'none', 'important');
  }

  // An Inertia entry can move the address bar before popstate runs. Remember
  // the rendered entry so cancelling a draft warning can traverse back to it.
  const navigation = window.navigation;
  const history = window.history;
  const positionKey = 'flintHistoryPosition';
  let position = typeof history?.state?.[positionKey] === 'number' ? history.state[positionKey] : 0;
  let address = window.location.href;
  function addressChanged() {
    if (pending) pending.changed = true;
    // Inertia does not emit navigate when replacing a history entry.
    window.dispatchEvent(new CustomEvent('flint:history-change'));
  }
  if (!navigation && history && (!script || script.hasAttribute('data-flint-history-app'))) {
    // Compatibility for browsers without the Navigation API. Add a position
    // only to Inertia's state; host and non-Inertia state are left untouched.
    for (const [method, step] of [['pushState', 1], ['replaceState', 0]]) {
      const write = history[method].bind(history);
      history[method] = (state, title, url) => {
        const next = position + step;
        const data = state && Object.hasOwn(state, 'page') ? { ...state, [positionKey]: next } : state;
        const previous = window.location.href;
        write(data, title, url);
        if (previous !== window.location.href) addressChanged();
        address = window.location.href;
        position = next;
      };
    }
  }

  let from;
  let pending;
  navigation?.addEventListener('navigate', event => {
    if (event.navigationType === 'traverse' && event.destination.sameDocument) {
      from = navigation.currentEntry?.key;
      address = navigation.currentEntry?.url ?? window.location.href;
    }
  });
  navigation?.addEventListener('currententrychange', event => {
    if ((event.navigationType === 'push' || event.navigationType === 'replace') &&
        event.from?.url !== window.location.href) addressChanged();
  });

  function currentEntry(event) {
    return navigation ? navigation.currentEntry?.key : event.state?.[positionKey];
  }

  function revalidate() {
    // Another tab can change the session without changing this document or
    // its tab storage. Let the server decide what this URL may now show.
    if (formResponse) {
      // Reloading a native response can resubmit its form. Replace the slot
      // with a GET; omit the fragment so this cannot be a same-document visit.
      const url = new URL(window.location.href);
      url.hash = '';
      window.location.replace(url.href);
      return;
    }
    window.location.reload();
  }

  function finish(attempt, accepted) {
    pending = undefined;
    attempt.restored?.();
    for (const guard of attempt.guards) guard.finish?.(accepted);
  }

  function current(attempt, expected) {
    try {
      return !attempt.changed && (!expected || window.location.href === expected) &&
        attempt.guards.every(guard => !guard.current || guard.current(expected));
    } catch {
      return false;
    }
  }

  function move(attempt, target) {
    if (navigation) {
      // An absolute key cannot overshoot if another traverse was queued.
      void navigation.traverseTo(target).finished.catch(() => {
        if (pending !== attempt || position === target) return;
        if (attempt.retries++ < 2) handlePending(attempt, position);
        else {
          finish(attempt, false);
          if (position !== attempt.source) revalidate();
        }
      });
      return;
    }
    if (attempt.correcting) return;
    const correction = {};
    attempt.correcting = correction;
    history.go(target - position);
    // If a queued user traversal shifted the cursor before go() executed,
    // wait for that batch to finish, then correct from the observed entry.
    window.setTimeout(() => {
      if (pending !== attempt || attempt.correcting !== correction) return;
      attempt.correcting = undefined;
      if (attempt.retries++ < 2) handlePending(attempt, position);
      else {
        const accepted = attempt.proceed && current(attempt);
        finish(attempt, !!accepted);
        if (accepted) {
          // Even a fragment-only target must reach the server.
          history.replaceState(history.state, '', attempt.url);
        }
        if (accepted || position !== attempt.source) revalidate();
      }
    }, 150);
  }

  function handlePending(attempt, entry) {
    if (entry === attempt.source || (attempt.proceed && entry === attempt.destination)) {
      attempt.correcting = undefined;
    }
    if (attempt.proceed && entry === attempt.destination) {
      // Another edit or a programmatic navigation can happen after approval
      // but before the browser actually performs the requested traversal.
      if (current(attempt, attempt.url)) {
        finish(attempt, true);
        if (binding) revalidate();
        return true;
      }
      attempt.proceed = false;
    }
    if (entry !== attempt.source) {
      // Restore the rendered page's address before showing (or keeping) its
      // warning. Repeated Back/Forward must not open a second dialog.
      if (!attempt.restored) {
        attempt.restoring = new Promise(resolve => { attempt.restored = resolve; });
      }
      for (const guard of attempt.guards) guard.restoring?.(attempt.restoring);
      move(attempt, attempt.source);
      return;
    }
    attempt.restored?.();
    attempt.restored = undefined;
    attempt.restoring = undefined;
    if (attempt.proceed !== undefined) {
      if (attempt.proceed) move(attempt, attempt.destination);
      else finish(attempt, false);
      return;
    }
    if (attempt.prompted) return;
    attempt.prompted = true;
    void confirmTraversal(attempt).then(accepted => {
      if (pending !== attempt) return;
      attempt.proceed = accepted;
      if (position === attempt.source) handlePending(attempt, position);
    });
  }

  async function confirmTraversal(attempt) {
    try {
      for (const guard of attempt.guards) {
        if (pending !== attempt || await guard.confirm() !== true) return false;
      }
      // Another listener may have taken time to decide. Earlier approvals
      // must still belong to the same mounted drafts.
      if (attempt.restoring) await attempt.restoring;
      return current(attempt);
    } catch {
      return false;
    }
  }

  window.addEventListener('popstate', event => {
    const sourceURL = address;
    address = window.location.href;
    const path = window.location.pathname;
    if (path !== scope.slice(0, -1) && !path.startsWith(scope)) return;
    if (binding) event.stopImmediatePropagation();
    const destination = currentEntry(event);
    const source = navigation ? from : position;
    from = undefined;
    // Unmarked host entries and equal positions give no safe traversal
    // distance. Leave them to the host, or revalidate a bound session.
    if (!navigation && (typeof destination !== 'number' || destination === source)) {
      if (pending) finish(pending, false);
      if (binding) revalidate();
      return;
    }
    if (destination !== undefined) {
      position = destination;
      if (pending) {
        const accepted = handlePending(pending, destination);
        if (!binding && !accepted) event.stopImmediatePropagation();
        return;
      }
      if (source !== undefined && source !== destination) {
        const guards = [];
        window.dispatchEvent(new CustomEvent('flint:history-revalidate', {
          detail: {
            source: sourceURL,
            destination: binding ? undefined : window.location.href,
            url: window.location.href,
            defer: (confirm, finish, restoring, current) => guards.push({ confirm, finish, restoring, current }),
          },
        }));
        if (guards.length) {
          if (!binding) event.stopImmediatePropagation();
          pending = { source, destination, guards, url: window.location.href, retries: 0 };
          handlePending(pending, destination);
          return;
        }
      }
    }
    if (pending) finish(pending, false);
    if (binding) revalidate();
  }, true);
  if (!binding) return;
  window.addEventListener('pagehide', event => {
    if (event.persisted) concealDocument();
  });
  window.addEventListener('pageshow', event => {
    if (!event.persisted) return;
    event.stopImmediatePropagation();
    concealDocument();
    revalidate();
  }, true);
})();
