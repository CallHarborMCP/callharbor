import { expect, test, type Page } from "@playwright/test";

// The OIDC scenario runs in a real browser against the main server, which is
// configured with the test simulator on port 4175 (see playwright.config.ts).
// The simulator is independent test tooling, so this spec proves the browser
// flow with a provider that is not CallHarbor code. It makes no claim about a
// production identity provider.

const ORIGIN = "http://127.0.0.1:4173";
const ROOT_USERNAME = "root";
const ROOT_PASSWORD = "correct horse battery root";

// A fresh user, not alice, so nothing else in the run shares this account.
const USERNAME = "oidcuser";
const PASSWORD = "oidc passphrase long";

const SIGN_IN_HEADING = "Sign in to CallHarbor";

async function signInLocally(page: Page, username: string, password: string) {
  await page.getByLabel("Username").fill(username);
  await page.getByLabel("Password").fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
}

const PROVIDER_HEADING = "Simulated identity provider";

// approveAtProvider completes the simulator's sign-in form. The browser is on
// the simulator's own page, so the redirect back to CallHarbor is a real
// cross-site navigation.
async function approveAtProvider(page: Page, subject: string) {
  await expect(page.getByRole("heading", { name: PROVIDER_HEADING })).toBeVisible();
  await page.getByLabel("Subject").fill(subject);
  await page.getByRole("button", { name: "Approve" }).click();
}

test.describe.serial("OIDC sign-in alongside local sign-in", () => {
  test("the sign-in page offers the configured provider", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("heading", { name: SIGN_IN_HEADING })).toBeVisible();
    await expect(page.getByRole("link", { name: "Continue with Sim" })).toBeVisible();
  });

  test("an administrator creates the fresh user and the user links the provider", async ({ browser }) => {
    const adminContext = await browser.newContext();
    const admin = await adminContext.newPage();
    await admin.goto("/");
    await signInLocally(admin, ROOT_USERNAME, ROOT_PASSWORD);
    await expect(admin.getByText("Signed in as root (administrator)")).toBeVisible();
    // Users lives under Administration (design D1), so open that item and then its Users area.
    await admin.getByRole("navigation", { name: "Sections" }).getByRole("button", { name: "Administration", exact: true }).click();
    await admin.getByRole("navigation", { name: "Administration sections" }).getByRole("link", { name: "Users", exact: true }).click();
    const createForm = admin.getByRole("region", { name: "Create user" });
    await createForm.getByLabel("Username").fill(USERNAME);
    await createForm.getByLabel("Initial password").fill(PASSWORD);
    await createForm.getByRole("button", { name: "Create user" }).click();
    await expect(admin.getByRole("status")).toHaveText(`Created user ${USERNAME}.`);
    await adminContext.close();

    const userContext = await browser.newContext();
    const user = await userContext.newPage();
    await user.goto("/");
    await signInLocally(user, USERNAME, PASSWORD);
    await expect(user.getByText(`Signed in as ${USERNAME} (user)`)).toBeVisible();

    await user.goto(`${ORIGIN}/settings`);
    const methods = user.getByRole("region", { name: "Sign-in methods" });
    await methods.getByRole("button", { name: "Link Sim" }).click();
    await methods.getByLabel("Current password to link Sim").fill(PASSWORD);
    await methods.getByRole("button", { name: "Continue to Sim" }).click();

    await approveAtProvider(user, "oidc-user-subject");
    const linkedMethods = user.getByRole("region", { name: "Sign-in methods" });
    await expect(user).toHaveURL(/\/settings$/);
    await expect(linkedMethods.getByRole("status")).toHaveText("Sign-in method linked to your account.");
    await expect(linkedMethods.getByText("An identity provider account is linked to your CallHarbor account.")).toBeVisible();
    await expect(linkedMethods.getByRole("button", { name: "Unlink identity provider" })).toBeVisible();
    await userContext.close();
  });

  test("the linked user signs out and signs back in through the provider", async ({ browser }) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    await page.goto("/");
    await expect(page.getByRole("heading", { name: SIGN_IN_HEADING })).toBeVisible();

    await page.getByRole("link", { name: "Continue with Sim" }).click();
    await approveAtProvider(page, "oidc-user-subject");
    await expect(page.getByText(`Signed in as ${USERNAME} (user)`)).toBeVisible();

    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByRole("heading", { name: SIGN_IN_HEADING })).toBeVisible();
    await context.close();
  });

  test("a provider error returns to the sign-in page with a fixed message", async ({ browser }) => {
    const context = await browser.newContext();
    const page = await context.newPage();
    await page.goto("/");
    await page.getByRole("link", { name: "Continue with Sim" }).click();
    await expect(page.getByRole("heading", { name: PROVIDER_HEADING })).toBeVisible();
    // The Subject field is required by the simulator page; Deny ignores its value.
    await page.getByLabel("Subject").fill("ignored");
    await page.getByRole("button", { name: "Deny" }).click();

    // The page reads and clears oidc_error on mount, so assert the visible
    // message first, then that the parameter no longer sits in the address bar.
    await expect(page.getByRole("alert")).toHaveText("The identity provider did not complete sign-in. Try again.");
    await expect(page).toHaveURL(/^http:\/\/[^/]+\/$/);
    await context.close();
  });
});
