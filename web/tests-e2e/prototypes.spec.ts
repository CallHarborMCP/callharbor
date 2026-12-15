import { expect, test, type Page } from "@playwright/test";
import { calls } from "../prototypes/fixtures/calls";
import { captureChecked } from "./visual-helpers";

// Visual review of the two design prototypes, served from prototypes-dist by vite
// preview on port 4179. Their baselines are the design evidence in docs/design/screenshots,
// one image per prototype, view and width: prototype-{a|b}-{view}-{phone|desktop}.png.
//
// The views are the ones each prototype really has. Prototype A has no search box, and
// its status filter always matches its fixture rows, so it has no reachable empty
// search state. Prototype B has no separate forbidden screen; its admin tab carries a
// denied state, which is captured as the forbidden view. These gaps are reported.

const sizes = {
  phone: { width: 390, height: 844 },
  desktop: { width: 1440, height: 900 },
} as const;

type Open = (page: Page) => Promise<void>;

const navigate = (name: string): Open => async (page) => {
  await page.getByRole("button", { name, exact: true }).click();
};

const views: Record<"a" | "b", { name: string; open: Open; heading: string }[]> = {
  a: [
    { name: "dashboard", open: async () => undefined, heading: "Overview" },
    { name: "calls", open: navigate("Calls"), heading: "Calls" },
    {
      name: "detail",
      // The table shows on desktop and the card list on phone. Each is hidden at the other
      // width, and getByRole skips hidden elements, so the first visible recipient button is used.
      open: async (page) => {
        await page.getByRole("button", { name: "Calls", exact: true }).click();
        await page.locator("button:visible", { hasText: calls[0].recipient }).first().click();
      },
      heading: "",
    },
    { name: "settings", open: navigate("Settings"), heading: "Appearance and recording" },
    { name: "admin", open: navigate("Admin"), heading: "Users" },
    {
      name: "forbidden",
      open: async (page) => {
        await navigate("Admin")(page);
        await page.getByRole("button", { name: "Simulate non-admin", exact: true }).click();
      },
      heading: "You do not have access",
    },
  ],
  b: [
    { name: "home", open: async () => undefined, heading: "Good afternoon" },
    { name: "calls", open: navigate("Calls"), heading: "Calls" },
    {
      name: "detail",
      open: async (page) => {
        await navigate("Calls")(page);
        await page.locator("button.b-row").first().click();
      },
      heading: "",
    },
    { name: "settings", open: navigate("Settings"), heading: "Appearance" },
    { name: "admin", open: navigate("Admin"), heading: "Users" },
    {
      name: "forbidden",
      open: async (page) => {
        await navigate("Admin")(page);
        await page.getByRole("button", { name: "Simulate non-admin", exact: true }).click();
      },
      heading: "Administrator access required",
    },
    {
      name: "empty-search",
      open: async (page) => {
        await navigate("Calls")(page);
        await page.getByRole("searchbox", { name: "Search calls" }).fill("no-such-recipient-zz");
      },
      heading: "No calls found",
    },
  ],
};

for (const proto of ["a", "b"] as const) {
  test.describe(`prototype ${proto}`, () => {
    for (const view of views[proto]) {
      for (const size of ["phone", "desktop"] as const) {
        test(`${proto}-${view.name} ${size}`, async ({ page }) => {
          const dims = sizes[size];
          await page.setViewportSize(dims);
          await page.goto(`/prototypes/${proto}/`);
          await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
          await view.open(page);
          if (view.heading) {
            await expect(page.getByText(view.heading, { exact: false }).first()).toBeVisible();
          }
          await captureChecked(page, dims, `prototype-${proto}-${view.name}-${size}`);
        });
      }
    }
  });
}
