/**
 * Keeps the session alive while the user is at work, and only then.
 *
 * The server mints a fresh token on every request but a background one
 * (`api/client.ts`), so a user who works without sending a request (a long
 * mapping, a form being filled) would be signed out at the expiry and lose
 * what is on the screen. On a key press or a click anywhere in the app this
 * calls `ApiClient.refreshIfAged`, which refreshes the token once it is 10
 * minutes old, as the Flutter UI's mapping form did on each edit. A tab nobody
 * touches is signed out at the expiry.
 */

import { useEffect } from "react";
import type { ApiClient } from "../api/client";

/** The events that count as the user being at work. */
export const ACTIVITY_EVENTS = ["keydown", "pointerdown"] as const;

export function useActivityRefresh(api: ApiClient): void {
  useEffect(() => {
    const onActivity = () => void api.refreshIfAged();
    // Capture, so an element that stops propagation still counts.
    const options: AddEventListenerOptions = { capture: true, passive: true };
    for (const name of ACTIVITY_EVENTS) window.addEventListener(name, onActivity, options);
    return () => {
      for (const name of ACTIVITY_EVENTS) window.removeEventListener(name, onActivity, options);
    };
  }, [api]);
}
