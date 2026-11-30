// CPIPES Execution Details: user/screens/cpipes-execution-details.
import { expect, test } from "@playwright/test";
import { screenshotsFor, signIn } from "../../lib/shots";
import { openRunScreen } from "./steps";

const { shot } = screenshotsFor("user/screens/cpipes-execution-details");

test("CPIPES Execution Details of the completed run", async ({ page }) => {
  await signIn(page);
  const { popup, table: steps } = await openRunScreen(page, "1767608400301", "View Execution Stats");
  await expect(popup).toContainText("Session 1767608400301");
  await expect(steps.locator("tbody tr")).toHaveCount(7);
  await shot(popup, "completed-run");
});
