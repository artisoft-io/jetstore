// The example spec: two images of Home for the contributors' page on screenshots
// (developer/contributing/screenshots), one of the whole window and one of a
// single element. Copy it to start a spec of your own.
import { test } from "@playwright/test";
import { openScreen, openTab, screenshotsFor, signIn, waitForTable } from "../../lib/shots";

const { shot } = screenshotsFor("developer/contributing/screenshots");

test("Home, the whole window and one table", async ({ page }) => {
  await signIn(page);
  await openScreen(page, "Home");

  // Pipelines Status is the tab Home opens on.
  await waitForTable(page);
  await shot(page, "home-pipelines-status");

  // An image cropped to one element: the archived runs' table alone.
  await openTab(page, "Archived Pipelines");
  const table = await waitForTable(page);
  await shot(table, "home-archived-pipelines-table");
});
