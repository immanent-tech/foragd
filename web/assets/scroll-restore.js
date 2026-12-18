/*
 * Copyright (c) 2026 Immanent Tech
 * SPDX-License-Identifier: AGPL-3.0-or-later
 */

/**
 * Save and restore scroll position across htmx history navigations.
 *
 * When the user goes Back to a paginated list (/articles, /subscriptions), htmx re-renders the page and
 * the server resets the list to its first page (the `from` parameter is dropped and `size` is widened to
 * cover everything loaded so far). Without intervention the browser lands at the top of the freshly
 * swapped content and the user loses their place. This module records scroll offsets in sessionStorage
 * (debounced) and scrolls back to the recorded offset when htmx completes a history restore.
 *
 * Offsets are keyed by pathname plus the query parameters *excluding* the pagination parameters
 * (`from`, `size`), so the entry saved while scrolling deep in a list is still found when the restore
 * comes back with a different (or missing) `from` value.
 *
 * This is a module rather than a hyperscript behavior because a history restore replaces `document.body`
 * wholesale (htmx restores with `swap: outerSync` on body): a behavior installed on body is destroyed
 * mid-restore along with its state, and its replacement is installed too late to see the
 * `htmx:after:swap` that completes the restore. Module-scoped state and window/document listeners
 * survive every swap.
 */

// Query parameters that change as the user paginates. Excluding them ties the saved position to the
// filtered list rather than to one page of it.
const VOLATILE_PARAMS = ['from', 'size']
const KEY_PREFIX = 'scroll:'

// Record the scroll offset at most every 100ms while scrolling.
const SAVE_DEBOUNCE_MS = 100

// After the restore swap, wait this long before the first scrollTo so htmx's own anchor handling and
// the first paint have run, then re-apply the position until it sticks or we give up: images, web
// fonts and the masonry layout can all make the document temporarily shorter than the saved offset
// (scrollTo clamps), so a single attempt can land in the wrong place.
const RESTORE_SETTLE_MS = 50
const RESTORE_MAX_TRIES = 40
const RESTORE_RETRY_MS = 75

// If a restore never completes — e.g. a second Back press aborts the in-flight restore request, and
// htmx swallows the AbortError without firing htmx:error — abandon the restore so scroll saving is
// not disabled for the rest of the session.
const RESTORE_WATCHDOG_MS = 10_000

// True while a history restore is in flight. Saves are suppressed: the freshly swapped page sits at
// scroll 0 (or clamps mid-restore), and recording that would overwrite the saved offset we are about
// to apply.
let saving = false

// Set when a restore begins, consumed by the next htmx:after:swap. One-shot, so an unrelated swap
// racing the restore is not mistaken for the restore's swap.
let pendingRestore = false

// The URL (path + search) htmx is restoring, captured from the event detail *before* htmx rewrites
// location to the response's HX-Push-Url/HX-Replace-Url.
let restoreHref = ''

let watchdog = 0

/**
 * The sessionStorage key for a URL: pathname plus query parameters with the pagination parameters
 * removed, so URLs differing only in `from`/`size` share one entry.
 */
function storageKey(href) {
  try {
    const url = new URL(href, location.origin)
    for (const param of VOLATILE_PARAMS) url.searchParams.delete(param)
    const qs = url.searchParams.toString()
    return KEY_PREFIX + url.pathname + (qs ? '?' + qs : '')
  } catch {
    // Unparseable URL (should not happen for same-origin links); fall back to the raw location.
    return KEY_PREFIX + location.pathname + location.search
  }
}

function save() {
  if (saving) return
  try {
    sessionStorage.setItem(storageKey(location.href), String(window.scrollY))
  } catch {
    // sessionStorage unavailable (private browsing, quota, ...); give up silently.
  }
}

function beginRestore(path) {
  saving = true
  pendingRestore = true
  restoreHref = path || ''
  clearTimeout(watchdog)
  watchdog = setTimeout(endRestore, RESTORE_WATCHDOG_MS)
}

function endRestore() {
  clearTimeout(watchdog)
  watchdog = 0
  saving = false
  pendingRestore = false
  restoreHref = ''
}

/**
 * Apply the saved scroll position. Runs on every htmx:after:swap but only acts on the one that
 * completed the pending restore.
 */
function restore() {
  if (!pendingRestore) return
  pendingRestore = false

  // The user navigated elsewhere while the restore was in flight (or the restore was aborted and a
  // different page swapped in): the saved offset belongs to the list page, not to whatever is here
  // now.
  try {
    if (new URL(restoreHref, location.origin).pathname !== location.pathname) {
      endRestore()
      return
    }
  } catch {
    // Cannot verify the target; proceed with the restore anyway.
  }

  let saved = null
  try {
    saved = sessionStorage.getItem(storageKey(restoreHref || location.href))
  } catch {
    // Ignore; fall through to "no saved position".
  }
  const y = saved === null ? NaN : parseInt(saved, 10)
  if (Number.isNaN(y)) {
    endRestore()
    return
  }

  console.log('scroll-restore: restoring scroll position', y)
  let tries = 0
  const step = () => {
    window.scrollTo({ top: y, left: 0, behavior: 'instant' })
    tries += 1
    if (Math.abs(window.scrollY - y) < 2 || tries >= RESTORE_MAX_TRIES) {
      endRestore()
      return
    }
    setTimeout(step, RESTORE_RETRY_MS)
  }
  setTimeout(step, RESTORE_SETTLE_MS)
}

function debounce(fn, ms) {
  let timer = 0
  return (...args) => {
    clearTimeout(timer)
    timer = setTimeout(() => fn(...args), ms)
  }
}

// We manage restoration ourselves; the browser's native scroll restoration would fight with it.
window.history.scrollRestoration = 'manual'

// Record on scroll (debounced) and before every htmx request: a request is about to change the page
// or leave it, so the last known offset must be written before the new page's scroll events start.
window.addEventListener('scroll', debounce(save, SAVE_DEBOUNCE_MS), { passive: true })
document.addEventListener('htmx:before:request', save)

// htmx reports the URL it is restoring in the event detail. Capture it now: by the time the swapped
// content lands, htmx has already rewritten location to the response's push/replace URL.
document.addEventListener('htmx:before:history:restore', (e) => beginRestore(e.detail?.path))

// Every swap is checked, but only the restore's swap has pendingRestore set.
document.addEventListener('htmx:after:swap', restore)

// Any failed request abandons the restore. (Aborted restore requests fire no event at all — htmx
// filters the AbortError out — so those are covered by the watchdog instead.)
document.addEventListener('htmx:error', endRestore)
