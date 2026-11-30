// user/how-to/read-process-errors: find the errors a run raised, and the
// records behind one of them; the records are not shown, being mostly the
// data set's empty columns. The run and its errors are 00_base.sql's.
import { expect, test } from "@playwright/test";
import { openScreen, screenshotsFor, signIn, waitForTable } from "../../lib/shots";
import { selectRow } from "./support";

const { shot } = screenshotsFor("user/how-to/read-process-errors");

test("Read a run's process errors", async ({ page }) => {
  await signIn(page);

  await openScreen(page, "Home");
  await waitForTable(page);
  await selectRow(page, "1767778200302");
  await shot(page, "run-with-errors");

  // A pop-up over Home since 4.1.26: wait for its table, not Home's.
  await page.getByRole("button", { name: "View Process Errors" }).click();
  const errors = page.getByRole("dialog", { name: "Pipeline Execution Errors" });
  await expect(errors.getByRole("heading", { name: "Pipeline Execution Errors" })).toBeVisible();
  await waitForTable(page, errors.locator(".jets-datatable").first());
  await shot(page, "process-errors");

  // View Input Records opens a dialog over the pop-up, the last in the document.
  await selectRow(errors, "MED100007");
  await errors.getByRole("button", { name: "View Input Records" }).click();
  const records = page.locator("dialog[open]").last();
  await expect(records.getByRole("heading", { name: "Table hc:Eligibility" })).toBeVisible();
  await waitForTable(page, records.locator(".jets-datatable").first());
});
