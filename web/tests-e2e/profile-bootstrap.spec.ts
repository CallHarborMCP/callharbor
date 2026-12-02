import { expect, test } from "@playwright/test";

// The profile server (playwright.config.ts, port 4177) starts with no
// administrator and no call worker. This spec creates the first administrator
// through the real first-run wizard, so the profile and settings specs that run
// after it need no API shortcut. The administrator's password is the fixed
// value the rest of the suite uses for root.
const ROOT_PASSWORD = "correct horse battery root";

test("first administrator is created through the setup wizard on the profile server", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Create the first administrator" })).toBeVisible();

  await page.getByLabel("Username").fill("root");
  await page.getByLabel("Password", { exact: true }).fill(ROOT_PASSWORD);
  await page.getByLabel("Confirm password").fill(ROOT_PASSWORD);
  await page.getByRole("button", { name: "Create administrator" }).click();

  await expect(page.getByRole("heading", { name: "Sign in to CallHarbor" })).toBeVisible();
});
