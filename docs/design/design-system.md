# CallHarbor design system

Source: `web/src/design/`. Components consume tokens; they do not hard-code colors.

## Tokens

`tokens.css` defines CSS custom properties on `:root`, selected by data attributes set on `<html>`:

- `data-theme`: `light` or `dark`. Resolved from the user's choice; `system` follows `prefers-color-scheme`.
- `data-preset`: `console` (default) or `harbor`.
- `data-accent`: `blue` (default), `teal`, `violet`, `green`.
- `data-density`: `comfortable` (default) or `compact`.

Spacing, radius, control size (44px minimum tap target) and motion durations are tokens. Reduced motion sets durations to 0.

## Appearance preferences

- Model and validation: `appearance.ts`. Unknown values fall back to defaults per field.
- Provider: `AppearanceProvider.tsx` applies attributes and follows OS scheme changes.
- Settings UI: `AppearanceSettings.tsx`, English-only copy.
- Storage: per user on the server (`GET`/`PUT /api/preferences/appearance`, table `user_preferences`). The choice follows the account across devices. `localStorage` holds only a per-user cache for the first paint and is overwritten by the server value on sign-in.

Preferences follow the account across devices. A theme, preset, accent or density saved on one device is applied on another device after sign-in, and `functional-gaps.spec.ts` checks this against the real server and SQLite.

## Layout and responsiveness

- Desktop (above 768px): a sidebar with the brand, grouped navigation (Calls, Configuration and, for administrators, Administration), and the signed-in account pinned at its foot. The sidebar is sticky at the top of the viewport and as tall as the viewport (`100vh`, or `100dvh` where supported). When its content is taller it scrolls itself, so the account block and Sign out stay reachable on long pages.
- Phone and tablet (768px and below): a compact sticky top app bar with the brand and a Menu button. Menu opens a panel that holds the same grouped navigation and the account block, in one column, so no label wraps onto a second row. The open panel is `position: fixed` under the bar, fills the space below it and scrolls itself when taller, so it is in view wherever the page is scrolled. The bar is sticky, not fixed, and no bottom bar is used. At these widths `html` has `scroll-padding-top` equal to `--topbar-height`, so a control that Tab or Shift+Tab reaches is scrolled clear of the bar.
- No horizontal scrolling of the page; tested at 320, 360, 390, 768, 1024 and 1440px.
- Tables and card lists: the calls list renders one or the other, chosen by a media query at 768px (`useMediaQuery`), not by CSS hiding. Only the chosen layout is in the DOM.
- Signed-out screens (setup, sign-in and the gate error) use `.ch-gate`. It centres one column of at most 26rem, inset from the viewport edges. Each child is at most the column width and can shrink. Without it, the forms ran to the viewport edges at 1440px. The "Continue with Sim" link sits in `.ch-gate .ch-provider-links a`, with a 44px minimum target height (`--control-min`, above the 24px WCAG 2.2 target-size minimum) and an 8px gap below the Sign in button. `visual-oauth.spec.ts` asserts both.
- Forms (setup, sign-in, admin user creation and password reset) use `ch-form` and `ch-field`. Labels sit above their inputs at 390px. `visual-wizard.spec.ts` and `visual-admin.spec.ts` assert this.

## Navigation

- Sections are URL paths: `/` (dashboard), `/calls`, `/calls/{id}`, `/profiles`, `/apps`. Settings has three pages: `/settings` (Appearance), `/settings/recording` (Recording and retention) and `/settings/sign-in` (Sign-in methods), with a `Settings sections` sub-navigation above the h1. An unknown settings address is "Page not found". Back and forward work.
- Administration is under `/admin/{area}` for administrators: `users`, `policies`, `sharing`, `audit`, `diagnostics` and `content`. `/users` stays as an alias of the Users area.
- Navigation items are buttons in a `Sections` navigation landmark, grouped under headings, with `aria-current="page"` on the active item. The visible label is the accessible name. The Menu panel on phones is an unnamed `aside`, so `Sections` is the only labelled landmark in the shell. The administration group has no heading and no name, because its one item already says "Administration".
- After a view change, focus moves to that view's h1.
- At 768px and narrower the Menu button has `aria-expanded` and `aria-controls` for the panel. Choosing a destination closes the panel. Escape closes it and returns focus to Menu. The Menu also closes on back and forward, and when the viewport becomes desktop. The closed panel is not in the tab order, and its Escape listener runs only while the panel is open.
- Non-administrators see no Administration group. Opening `/users` or any `/admin/*` path shows "This page is available to administrators only." The server still returns 403 for the underlying API.
- Administrators see one "Administration" item, in its own unnamed group, with the full label. The visible text and the accessible name are the same, with no short form and no `aria-label`. `admin.spec.ts` asserts that the label stays on one line at every width.
- Inside an administration area, a sub-navigation (`nav.ch-subnav`, labelled "Administration sections") sits above the h1. Its six links are real links, and the current one has `aria-current="page"`. Tab order is primary navigation, then the sub-navigation, then the h1 and content.

## Administration

- `ch-subnav`: the area links. Wraps, never scrolls sideways. Two per row at 360px and narrower.
- `ch-limit-field` and `ch-limit-cap`: a limit input with its installation cap beside it. Two columns from 560px; one column below.
- `ch-choice-list` and `ch-choice`: radio option cards. The selected card is outlined and tinted, so colour is not the only cue.
- Users (`UserAdmin`): each row shows its role, status, counts and the actions Make admin/Make user, Deactivate/Activate, Unlink SSO and Revoke sessions and app access. Password reset is not open in the row. A "Reset password" button reveals a form with a "New password for {user}" field and Save password / Cancel. Opening focuses the field. Escape or Cancel closes the form, clears the typed value and returns focus to the button. A failed save keeps the form open with the value. A successful save closes it. The disclosure has `aria-expanded` and `aria-controls`.
- `ch-row-reset`: the row's reset form, capped at 28rem, with a top rule separating it from the actions.
- `ch-create-user`: the Create user form in its own `ch-panel`, capped at 36rem. It sits below the users list, so its inputs do not span the page.
- Confirmations for destructive actions and the self-role note are unchanged: the "You cannot change your own role or status" note and the revoke confirm keep their wording and focus behaviour.
- `ch-table-wrap:focus-visible`: the focus ring for a scrolling table wrapper, which takes keyboard focus.
- `ch-badge--outcome-denied`: the audit "Denied" outcome. The text carries the meaning, not the colour.
- `ch-diagnostics-panels`: the diagnostics detail panels. One column on phones, two from 768px.
- `ch-diagnostics` and `ch-content-access`: the roots of the diagnostics and content access screens. They are grids that may shrink, so wide content cannot widen the page.
- Confirmations for destructive actions use `ch-grant-confirm` (`role="group"` with a label). Focus opens on the safe button. Escape cancels and returns focus to the trigger.

## Stats

- Dashboard numbers come from one stats request per window (7 days, 30 days, all time). The window control uses `aria-pressed`.
- Layout, top to bottom: the window control, a compact KPI strip (`ch-kpis`: total calls, connected calls, success rate), then recent calls beside the task outcomes and cost panels from 960px (one column below). Technical status sits last, in a collapsed `<details>`.
- Connected calls and task success are separate figures. Connected means the call reached the recipient; it does not mean the task succeeded. Success rate counts only assessed calls, and shows "—" when none are assessed.
- Technical status lists only the states that have calls, because most states are zero for most accounts. It says how a call ran, not whether the task was done.
- Costs are grouped by currency and never summed across currencies. Confirmed and estimated costs are separate groups, and calls without cost data are counted in a note.
- A window with no calls hides the outcome, technical and cost panels. The recent-calls panel then shows the empty message.

## Badges

- Status and outcome are text badges (`ch-badge`, with `ch-badge--{status}` and `ch-badge--outcome-{outcome}` modifiers). Color supports the text and never replaces it.
- Pending assessment is dashed, to read as "not yet known" rather than as a result.

## Table and card patterns

- Desktop table: `<caption>`, `<th scope="col">` headers, recipient as the only link in the row.
- Phone card list: each card is one link to the call. The recipient and muted number share the first line, time and duration the second, then badges with the cost (shown only when it has an amount) on the last row.
- Filters: the search field's character limit and separator hint sit under the input and are linked with `aria-describedby`. Status and Outcome selects sit side by side on phones.
- Missing recipient reads "No recipient recorded". Timestamps use `<time dateTime>`.

## Accessibility

- Focus ring uses a token, 3px outline, visible on all interactive controls.
- Toggle groups use `aria-pressed`; the swatch buttons are labelled.
- Settings changes are announced through a polite live region. The calls list announces its count and "more calls loaded" the same way.
- axe checks (WCAG 2.0/2.1/2.2 A and AA) report no critical or serious violations on the settings screen in light and dark.

## Call detail (issue #85)

`/calls/{id}` is one page of independent sections. Each section has its own loading, error and Retry state, and aborts its request on unmount. A failed section never hides the others.

- Layout: one column on phones and tablets. From 960px, the main column (summary header, outcome, recording, conversation) sits beside a side column (brief, timeline, technical details). The side column's sections are collapsed by default, so the page is short.
- Summary header (`CallFacts`): the recipient is the title, then the number, the status and outcome badges, and the date, connected time, cost, language, answered and ended times. The status-versus-outcome note appears once, here. Raw codes are not shown in the header.
- Outcome (`OutcomePanel`): the outcome badge and one human sentence, then the reasons in words and the evidence. Evidence lists the criterion number and text, a Met or Not met badge, and a link that moves focus to `#turn-{seq}` without changing the URL. The transcript is always rendered, so the link works whatever the side column shows. A turn that is not loaded yet (the transcript is loading, failed, or the turn is on a later page) is not focused: a status line under the evidence names the turn and says why, and points to Retry or "Load more turns". Pending reads "Not assessed yet". Raw reason and event codes are in Technical details.
- Recording (`RecordingPlayer`): directly above the conversation. Nothing is requested when recording was off. Otherwise metadata decides the state: a native `audio` element for complete or partial audio, "Recording in progress" with no player, or a plain message for 404 and 503. Partial recordings show a warning with their flags as labels, and their raw codes in a "Technical codes" disclosure. The download link uses `download_path?download=1`.
- Conversation (`TranscriptPanel`): the primary section, always rendered. Each turn is a compact row, `li#turn-{seq}`, with a speaker label and a left accent rule (Assistant in accent, Recipient in muted, System dashed), so the speaker is never shown by colour alone. The start time is a seek button when the recording can play. A turn gets one muted note line, and only when it adds something: a fidelity caveat, a played time, or a quality flag. Partial turns carry a "Partial" badge. Paged with "Load more turns".
- Brief (`BriefPanel`): a collapsed disclosure with the full brief, with no truncation. Text uses `white-space: pre-wrap` and `overflow-wrap: anywhere`. Success criteria are a numbered list, because evidence refers to them by index. A purged brief reads "removed by retention".
- Timeline (`EventTimeline`): a collapsed disclosure. A known kind gets an English label, and an unknown kind gets a readable fallback. Each event shows its label, time, state and reason in words. Problems carry a text marker, "Problem:", and a left rule, so colour is never the only cue. Each event has a "Technical" disclosure with its raw kind, sequence, state and reason codes, and detail pairs. Paged with "Load more events".
- Technical details (`TechnicalDetails`): a collapsed disclosure that holds the raw identifiers: the technical status code, the technical reason and its code, the task outcome code, the assessment source, the outcome reason codes, the evidence references, and the immutable brief record (version and sha256). Nothing is removed from the page, only moved here.
- Disclosures are native `details` elements with a `summary` that holds the section heading, so the region keeps its heading name. The "Show" and "Hide" cue is on the summary, not the heading. Each summary is a 44px target.

Tokens used: `--accent` for the assistant rule and cues, `--muted` for the recipient rule and secondary text, `--warn` for partial banners, `--fail` only with the problem rule and the error alert, `--accent-soft` for the focused turn.

The call detail screens are covered by visual regression baselines in `web/tests-e2e/__screenshots__/`. They are captured from the production build on the visual server, with synthetic seeded data, and they are compared with pinned settings. The call-detail images are `call-detail-recorded-*` (recorded call, 1440 px and 390 px, light and dark). See `docs/development/browser-e2e.md` for how the baselines are made and reviewed.

## Not yet covered

- Automated visual baselines cover the setup wizard, signed-in screens (both themes, presets, empty and detail states), AI profiles, the recording consent dialog, the section error and not-found states, administration screens, 200% and 400% zoom, the consent and connected-apps screens, the sign-in screens, and the prototypes. The "Last 7 days" dashboard window is not captured, because it is computed from the live clock.
- Recording-off call detail is not a baseline. It is covered by functional tests (`call-detail.spec.ts`, "Recording was off for this call.") and by `settings.spec.ts`.
- Automated checks do not replace a visual review. Baseline updates are reviewed independently before they are committed.
