// The workspace's Global Configuration dialog (user/concepts/global-configuration),
// opened from the JetStore Workspace menu, which it heads. It is a button
// rather than a link, so openFlowMenu does not reach it. Cancelled, so nothing
// is saved.
import { expect, test } from "@playwright/test";
import { screenshotsFor, settle, signIn } from "../../lib/shots";

const { shot } = screenshotsFor("user/concepts/global-configuration");

test("Global Configuration dialog", async ({ page }) => {
  await signIn(page);
  await page.getByLabel("Open a configuration flow").click();
  await page
    .getByRole("navigation", { name: "Configuration flows" })
    .getByRole("button", { name: "Global Configuration", exact: true })
    .click();
  const dialog = page.locator("dialog[open]");
  await expect(dialog).toBeVisible();
  await settle(page);
  await shot(dialog, "workspace-global-config-dialog");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toHaveCount(0);
});
