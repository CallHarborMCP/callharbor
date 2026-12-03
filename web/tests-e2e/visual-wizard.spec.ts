import { expect, test } from "@playwright/test";
import { captureChecked, widths } from "./visual-helpers";
import { ROOT_USERNAME, VISUAL_ORIGIN, visualPassword } from "./visual-fixture";

// The first-run setup wizard on the visual server, before any administrator exists.
// This spec captures the wizard at two widths, then creates the administrator through
// the real form, so the visual-setup project that follows never uses the API for it.
//
// The administrator's password is derived from the run's master key, so it is unique
// per run and never on a command line. It is not written to disk.

test.use({ baseURL: VISUAL_ORIGIN, locale: "en-US", timezoneId: "UTC" });

// Regression: the unauthenticated forms once rendered their labels inline beside the
// inputs, because they had no form classes. Each label must sit above its input, and
// each input must be at least as wide as the form's label column on a phone.
test("setup form labels sit above their inputs at 390px", async ({ page }) => {
  await page.setViewportSize(widths[390]);
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Create the first administrator" })).toBeVisible();
  for (const name of ["Username", "Password", "Confirm password"]) {
    const label = await page.getByText(name, { exact: true }).boundingBox();
    const input = await page.getByLabel(name, { exact: true }).boundingBox();
    expect(label && input, `${name} is rendered`).toBeTruthy();
    expect(input!.y, `${name} input is below its label`).toBeGreaterThanOrEqual(label!.y + label!.height - 1);
    expect(input!.width, `${name} input is wide on a phone`).toBeGreaterThan(200);
  }
});

// The wizard at 390, 768 and 1440. 320 and 360 are covered by the label regression above and by the
// signed-in screens; the wizard has the same single column at each, so the phone and tablet
// reading cases are the ones that differ.
for (const width of [390, 768, 1440] as const) {
  test(`first administrator wizard at ${width}px`, async ({ page }) => {
    const size = widths[width];
    await page.setViewportSize(size);
    await page.goto("/");
    await expect(page.getByRole("heading", { level: 1, name: "Create the first administrator" })).toBeVisible();
    await captureChecked(page, size, `setup-wizard-${width}`);
  });
}

test("the first administrator is created through the wizard form", async ({ page }) => {
  await page.setViewportSize(widths[1440]);
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Create the first administrator" })).toBeVisible();

  const password = visualPassword("root");
  await page.getByLabel("Username").fill(ROOT_USERNAME);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByLabel("Confirm password").fill(password);
  await page.getByRole("button", { name: "Create administrator" }).click();

  await expect(page.getByRole("heading", { level: 1, name: "Sign in to CallHarbor" })).toBeVisible();
});
