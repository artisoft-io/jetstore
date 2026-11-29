// Pipeline Execution Details: user/screens/pipeline-execution-details.
import { expect, test } from "@playwright/test";
import { screenshotsFor, signIn } from "../../lib/shots";
import { openRunScreen } from "./steps";

const { shot } = screenshotsFor("user/screens/pipeline-execution-details");

test("Pipeline Execution Details of the failed run", async ({ page }) => {
  await signIn(page);
  const { popup, table: steps } = await openRunScreen(page, "1767868200303", "View Execution Details");
  await expect(popup).toContainText("Session 1767868200303");
  await expect(steps.locator("tbody tr")).toHaveCount(4);
  await shot(popup, "failed-run");
});
