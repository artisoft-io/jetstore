/**
 * The banner region, shared by every screen.
 *
 * The original editor kept `error` and `status` in its own state and
 * rendered its own banners; with more than one screen that becomes one banner
 * implementation per screen, each free to disagree about where messages appear
 * and how they are dismissed. So the shell owns the region and screens raise
 * into it.
 *
 * Deliberately two levels and no more. `error` is a failure the user must see;
 * `status` is a completed action worth confirming. A third level always turns
 * out to be one of those two with a different colour.
 *
 * **And the first one to arrive was exactly that** (November 2026): a save the
 * server accepts with warnings is a completed action the user must read, so it
 * is a status with a `warn` tone, shown in the warning colours, rather than a
 * third level with its own rules about what supersedes what.
 *
 * ## Over an open dialog (JM-421, 2026-11-28)
 *
 * The shell draws the banners under its top bar, and a modal `<dialog>` is in
 * the browser's top layer with the rest of the document inert behind its
 * backdrop. So a failure raised from inside a dialog (a *View Rule Session* that
 * cannot load, inside a run's Process Errors pop-up) landed where the user could
 * neither read nor dismiss it. **The banners move into the dialog**: every
 * `ModalDialog` offers a slot (`useBannerSlotRegistration`), and while one is
 * open the shell portals its banners into the slot of the topmost
 * (`useBannerSlot`). A descendant of the dialog is in the top layer with it and
 * is not inert, so the dismiss button works; the slot is fixed to the top of
 * the viewport, where the banners are without a dialog.
 *
 * The other way to do it, the banner in the top layer on its own account as a
 * popover, was not taken: a popover outside a modal dialog is drawn above it but
 * is still inert, so its dismiss button would not answer a click (measured in
 * Chromium, 2026-11-28, as was the slot's banner answering one with the dialog
 * scrolled).
 *
 * Topmost is the one registered last. Registration runs in the effect that
 * calls `showModal`, so the order of the slots is the order of the top layer,
 * nested dialogs included.
 */

import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";

/** Offers a dialog's banner slot to the shell; returns the release. */
export type RegisterBannerSlot = (slot: HTMLElement) => () => void;

const BannerSlotRegistrationContext = createContext<RegisterBannerSlot | null>(null);
const BannerSlotContext = createContext<HTMLElement | null>(null);

/** How a status reads: `ok`, the default, or `warn` for one the user must read. */
export type StatusTone = "ok" | "warn";

export interface Notifications {
  error: string | null;
  status: string | null;
  statusTone: StatusTone;
  setError(message: string | null): void;
  setStatus(message: string | null, tone?: StatusTone): void;
  /** Clears both, which is what a screen change should do. */
  clear(): void;
}

const NotificationsContext = createContext<Notifications | null>(null);

export function NotificationsProvider({ children }: { children: ReactNode }) {
  const [error, setErrorState] = useState<string | null>(null);
  const [status, setStatusState] = useState<string | null>(null);
  const [statusTone, setStatusTone] = useState<StatusTone>("ok");

  // An error supersedes a status: the success line from the previous action is
  // not what the user needs to read once something has failed.
  const setError = useCallback((message: string | null) => {
    setErrorState(message);
    if (message != null) setStatusState(null);
  }, []);

  const setStatus = useCallback((message: string | null, tone: StatusTone = "ok") => {
    setStatusState(message);
    setStatusTone(tone);
  }, []);
  const clear = useCallback(() => {
    setErrorState(null);
    setStatusState(null);
  }, []);

  const value = useMemo<Notifications>(
    () => ({ error, status, statusTone, setError, setStatus, clear }),
    [error, status, statusTone, setError, setStatus, clear],
  );

  // The open dialogs' slots, in the order they opened: the last is on top.
  const [slots, setSlots] = useState<HTMLElement[]>([]);
  const registerSlot = useCallback<RegisterBannerSlot>((slot) => {
    setSlots((open) => [...open, slot]);
    return () => setSlots((open) => open.filter((s) => s !== slot));
  }, []);
  const topSlot = slots.at(-1) ?? null;

  return (
    <NotificationsContext.Provider value={value}>
      <BannerSlotRegistrationContext.Provider value={registerSlot}>
        <BannerSlotContext.Provider value={topSlot}>{children}</BannerSlotContext.Provider>
      </BannerSlotRegistrationContext.Provider>
    </NotificationsContext.Provider>
  );
}

/**
 * How a dialog offers its slot. Null outside the shell, where nobody draws
 * banners: a dialog rendered by itself in a test then offers none.
 */
export function useBannerSlotRegistration(): RegisterBannerSlot | null {
  return useContext(BannerSlotRegistrationContext);
}

/** The topmost open dialog's slot, or null when no dialog is open: where the shell draws the banners. */
export function useBannerSlot(): HTMLElement | null {
  return useContext(BannerSlotContext);
}

export function useNotifications(): Notifications {
  const value = useContext(NotificationsContext);
  if (!value) {
    // A screen rendered outside the shell is a wiring mistake, and silently
    // swallowing its error messages is the worst way to find out.
    throw new Error("useNotifications must be used inside the app shell");
  }
  return value;
}
