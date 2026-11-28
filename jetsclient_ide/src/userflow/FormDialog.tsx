/**
 * A form document, rendered over the current screen, and the debt
 * left for whoever needed one first.
 *
 * ## What was missing, exactly
 *
 * `showDialog` and `doActionShowDialog` open a `configForm` in a modal, and
 * `actionDispatch.requestFor` has resolved both — with their parameters, and with
 * the action grammar's precedence rule — for some time. `FormRenderer` has drawn a
 * form document since the flow runner. **Neither end was missing; the thing between
 * them was.** It was filed as debt rather than as a task on the stated ground that a
 * speculative host built against no consumer is worse than none, and that the
 * first screen needing one should build it. `/workspaces` has seven, which is
 * more dialogs than the rest of the ported screens have between them.
 *
 * ## Why it lives here
 *
 * `src/userflow/` is the one directory a screen and a flow both already import
 * from. A dialog is a form document plus a scrim: `FormRenderer` is here, `Form`
 * is here, and putting the modal in `src/shell/` would give the session gate and
 * the chrome a dependency on the document schema they otherwise have none of.
 * `src/screens/` would be worse still, because `FlowRunner` lives there and a
 * *flow* is not a screen — the consumer that most needs this is the one that
 * would then be importing sideways.
 *
 * Agreed with the other screens' authors before it was built, because Home,
 * Process Errors, Rules Configuration and User Administration all need it, and a
 * placement decided twice is a placement decided wrongly once.
 *
 * ## It is a `<dialog>`, and the browser owns the hard parts
 *
 * `showModal()` gives focus trapping, the inert background, the top layer and
 * Escape-to-dismiss without a line of code, and gets them right for a screen
 * reader. The one thing it does *not* give is a confirmation before Escape, and
 * the Dart does not either: `showDialog` there is dismissible and the Cancel
 * button and a barrier tap both `Navigator.pop()` with no result. So Escape
 * resolves the promise with `"cancel"`, which is what a barrier tap did.
 *
 * ## Opening one is awaitable, because the Dart's is
 *
 * `showDialog<T>` returns a `Future<T?>` and every caller in `jetsclient` awaits
 * it — the table wants to know whether to refresh, because an insert that
 * succeeded returns `DTActionResult.okDataTableDirty`
 * (`jetsclient/lib/components/data_table.dart`, `actionDispatcher`). Reproducing
 * that as a promise is what lets a screen write `if (await open(...) === "ok")
 * refresh()` instead of threading a callback through the modal.
 *
 * ## What it does not do, stated rather than discovered
 *
 * **It does not seed form state and it does not clear it.** The caller does both,
 * because the caller is the one holding the `navigationParams` the action
 * resolved and the one that knows which group they belong in. Doing it here would
 * mean this component decided a dialog's group, and `FormState` is shared with
 * the screen underneath — a dialog that cleared on close would erase the
 * selection the table published.
 */

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";

import { useBannerSlotRegistration } from "../shell/notifications";
import { FormRenderer, type FormHost } from "./FormRenderer";
import type { Form, FormAction } from "./form";
import type { FieldError } from "./validateForm";

/**
 * How a dialog ended.
 *
 * Three outcomes rather than a boolean, because the table's reaction differs:
 * `ok` means the action ran and the rows may have changed, so refresh;
 * `cancel` means nothing happened; `failed` means the action ran and reported,
 * and the banner already carries the message.
 *
 * The Dart collapses the last two — `postInsertRows` pops with a dirty-table
 * result on success and with a plain pop on failure, having written the message
 * into form state — so this is one distinction more than it makes. It is kept
 * because a caller that refreshes on failure re-queries for nothing, and a caller
 * that treats failure as cancellation cannot tell the user why the row did not
 * change.
 */
export type DialogOutcome = "ok" | "cancel" | "failed";

/** The standard Cancel key, which every dialog in the corpus declares. */
export const DIALOG_CANCEL = "dialogCancel";

export interface FormDialogProps {
  /**
   * The dialog's heading. Taken from the *form* rather than passed separately —
   * `FormConfig.title` is what the Dart puts in the `AlertDialog`'s title slot,
   * and 32 of the 32 non-flow forms that are dialogs declare one.
   */
  form: Form;
  host: FormHost;
  errors: FieldError[];
  /** Called with `cancel` when the browser dismisses the dialog. */
  onDismiss(): void;
}

export function FormDialog({ form, host, errors, onDismiss }: FormDialogProps): ReactNode {
  return (
    <ModalDialog label={form.title ?? "Dialog"} onDismiss={onDismiss}>
      <FormRenderer form={form} host={host} errors={errors} />
    </ModalDialog>
  );
}

export interface ModalDialogProps {
  /** The accessible name. A form dialog passes its title. */
  label: string;
  /** Called when the browser dismisses the dialog, and on a backdrop click if asked for. */
  onDismiss(): void;
  /**
   * Whether a click on the backdrop dismisses. **Off unless asked for**, and the
   * default is what every form dialog has always had rather than a choice made
   * here — see the note on `onCancel` below.
   */
  dismissOnBackdrop?: boolean;
  /**
   * **`wide` for a dialog that holds a table**, since 2026-11-28 (the pipeline
   * execution pop-ups, `screens/ExecutionPopup.tsx`): the viewport less the
   * 16 px margin, up to 1800 px, where the default stops at 1200 px. An attribute
   * rather than a second class, so `className` stays the one literal
   * `dialogStyles.test.ts` asserts; the phone rule still makes it full screen.
   */
  size?: "wide";
  children: ReactNode;
}

/**
 * The one `<dialog>` element in the app. Since
 * 2026-10-01.
 *
 * **Split out of `FormDialog` so a confirmation that is not a form document
 * does not grow a second dialog system.** The Infer Server Admin screen's stop
 * confirmation is two buttons and a sentence, one of them gated on a
 * capability through `ActionButton`; expressing it as a form document would have
 * meant a document for a sentence. Everything that made `FormDialog` a modal
 * lives here unchanged — `showModal`, the jsdom fallback, Escape as dismissal —
 * and the `.uf-dialog` class that `styles.css` sizes is set in exactly one
 * place, which is what lets that rule say it reaches every dialog.
 */
export function ModalDialog({
  label,
  onDismiss,
  dismissOnBackdrop = false,
  size,
  children,
}: ModalDialogProps): ReactNode {
  const ref = useRef<HTMLDialogElement>(null);
  // Where the press began. A click whose press started inside the dialog — a
  // text selection dragged past its edge — is not a backdrop click, and the
  // browser reports it on the dialog element all the same.
  const pressedOnBackdrop = useRef(false);

  useEffect(() => {
    const element = ref.current;
    if (element === null) return;
    // `showModal` rather than the `open` attribute: only the former puts the
    // element in the top layer, makes the rest of the document inert and traps
    // focus.
    //
    // **jsdom does not implement it**, and the fallback is a real decision rather
    // than a test shim. Setting `open` renders the dialog and gives it its ARIA
    // role, which is everything a test can observe; what is lost — the top layer,
    // the inert background, the focus trap — is exactly what jsdom has no
    // concept of. So the fallback is *only* reachable where the missing
    // behaviour is unobservable, and a browser never takes it.
    if (!element.open) {
      if (typeof element.showModal === "function") element.showModal();
      else element.setAttribute("open", "");
    }
    return () => {
      if (element.open) {
        if (typeof element.close === "function") element.close();
        else element.removeAttribute("open");
      }
    };
  }, []);

  // The shell's banners, while this is the topmost dialog (JM-421): behind the
  // backdrop they could be neither read nor dismissed. Registered after the
  // effect above calls `showModal`, so the shell's order of slots is the top
  // layer's. See `shell/notifications.tsx`.
  const registerBannerSlot = useBannerSlotRegistration();
  const bannerSlot = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const slot = bannerSlot.current;
    if (registerBannerSlot === null || slot === null) return;
    return registerBannerSlot(slot);
  }, [registerBannerSlot]);

  /**
   * A press or click on the backdrop is reported on the `<dialog>` itself, at a
   * point outside its box; one on the dialog's own padding is on the element
   * too, inside it. The box test is what tells them apart.
   */
  const onBackdrop = (event: { target: EventTarget; clientX: number; clientY: number }) => {
    const element = ref.current;
    if (element === null || event.target !== element) return false;
    const box = element.getBoundingClientRect();
    return (
      event.clientX < box.left ||
      event.clientX > box.right ||
      event.clientY < box.top ||
      event.clientY > box.bottom
    );
  };

  return (
    <dialog
      ref={ref}
      className="uf-dialog"
      data-size={size}
      aria-label={label}
      // Escape lands here. ~~Escape and a backdrop click both land here.~~
      // **Corrected 2026-10-01: a backdrop
      // click does not.** A modal `<dialog>` with no `closedby` attribute
      // treats only a close request — Escape, or a phone's back gesture — as
      // dismissal, and a click on its backdrop does nothing at all. So form
      // dialogs have never closed on a backdrop click, whatever the Dart's
      // dismissible barrier did; `dismissOnBackdrop` is how a caller asks.
      //
      // **Only this dialog's own events, since 2026-11-28.** A dialog can now
      // open inside another (a Process Errors pop-up opens *View Input
      // Records*), and React delivers `cancel` and `close` to every ancestor's
      // handler although the browser's events do not bubble. Without the target
      // test, Escape on the inner dialog closed the outer one with it.
      onCancel={(event) => {
        if (event.target !== event.currentTarget) return;
        event.preventDefault();
        onDismiss();
      }}
      onClose={(event) => {
        if (event.target !== event.currentTarget) return;
        onDismiss();
      }}
      {...(dismissOnBackdrop
        ? {
            onMouseDown: (event: ReactMouseEvent<HTMLDialogElement>) => {
              pressedOnBackdrop.current = onBackdrop(event);
            },
            onClick: (event: ReactMouseEvent<HTMLDialogElement>) => {
              const fromBackdrop = pressedOnBackdrop.current && onBackdrop(event);
              pressedOnBackdrop.current = false;
              if (fromBackdrop) onDismiss();
            },
          }
        : {})}
    >
      {registerBannerSlot !== null && <div ref={bannerSlot} className="uf-dialog__banners" />}
      {children}
    </dialog>
  );
}

/** What a caller asks for when it opens one. */
export interface DialogRequest {
  /** The form document's key, for the caller's own resolution. */
  form: string;
  /** `navigationParams` and `stateFormNavigationParams`, already resolved. */
  params: Record<string, string>;
}

export interface OpenDialog {
  /** The request currently on screen, or null. */
  readonly request: DialogRequest | null;
  /** Opens one and resolves when it closes. */
  open(request: DialogRequest): Promise<DialogOutcome>;
  /** Closes the open one with an outcome. A form action calls this. */
  close(outcome: DialogOutcome): void;
}

/**
 * Open/close state for one dialog at a time, and the promise that resolves.
 *
 * **One at a time per hook, which is the corpus, not a simplification.** No
 * `configForm` in either corpus opens a second dialog from its own: the seven of
 * `workspaceRegistryTable` are all terminal, and `pipelineExecStatusTable`'s one
 * is a viewer. A stack would be machinery with no consumer, which is the
 * argument made about this whole component.
 *
 * **Corrected 2026-11-28 (JM-422): this read as though no dialog ever opens
 * over another, and two can now be open at once, from two hooks.** Since the pipeline execution
 * pop-ups (`screens/ExecutionPopup.tsx`), a screen that has dialogs of its own
 * can sit inside a `ModalDialog`: Home opens the Process Errors pop-up from its
 * own state, and Process Errors' hook opens *View Input Records* or *View Rule
 * Session* over it. Each hook still holds one; what nesting needs is in
 * `ModalDialog` (its own `cancel` and `close` only, and the shell's banners in
 * the topmost dialog), not here.
 *
 * The resolver is held in a ref rather than in state because settling a promise
 * is not a render: putting it in state would re-render on open *and* on the
 * resolver being stored, and the second render has nothing to show.
 */
export function useFormDialog(): OpenDialog {
  const [request, setRequest] = useState<DialogRequest | null>(null);
  const resolver = useRef<((outcome: DialogOutcome) => void) | null>(null);

  const close = useCallback((outcome: DialogOutcome) => {
    setRequest(null);
    const resolve = resolver.current;
    resolver.current = null;
    // A close with nothing waiting is not an error — a screen may close a dialog
    // in a cleanup — so this is a guard rather than a throw.
    if (resolve !== null) resolve(outcome);
  }, []);

  const open = useCallback(
    (next: DialogRequest) =>
      new Promise<DialogOutcome>((resolve) => {
        // Settling any previous promise first: leaving one pending would leak an
        // awaiting caller for the lifetime of the screen.
        const previous = resolver.current;
        if (previous !== null) previous("cancel");
        resolver.current = resolve;
        setRequest(next);
      }),
    [],
  );

  return { request, open, close };
}

/**
 * Whether a form action is the standard Cancel.
 *
 * A dialog's buttons are ordinary `FormAction`s and reach the caller through
 * `onFormAction`; the Cancel one is the only key whose behaviour belongs to the
 * dialog rather than to the action document. Every other key names an entry the
 * caller runs.
 *
 * **`viewGitLogWorkspaceDialog` is the case that makes this a function rather
 * than a comparison at one call site**: its single button is labelled *Close*,
 * styled `dialogOk`, and its key is `dialogCancel`
 * (`jetsclient/lib/modules/workspace_ide/form_config.dart`,
 * `FormKeys.viewGitLogWorkspace`). A viewer's only exit is a cancel, and reading
 * the label or the style instead of the key would get it wrong.
 */
export const isDialogCancel = (action: FormAction): boolean => action.action === DIALOG_CANCEL;
