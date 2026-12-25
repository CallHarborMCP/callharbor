# Design direction

Two interactive prototypes were compared: `web/prototypes/a` (Console) and `web/prototypes/b` (Harbor cards). **Prototype A (Console) was chosen** by the human board user. That records the choice of direction, not a visual approval of a release. The production design is described in [design-system.md](design-system.md), which this note does not change.

- **Rationale.** CallHarbor is an operations tool for call history, administration and diagnostics. A dense table and sidebar suit repeated scanning of many calls better than B's card-led layout. B's warmer surfaces are kept as the `harbor` preset (`web/src/design/appearance.ts`), so users can still choose that look.
- **Prototypes and baselines.** The prototype sources are in `web/prototypes/a` and `web/prototypes/b`, built by `web/vite.prototypes.config.ts`. Their baselines are in `docs/design/screenshots/` (`prototype-{a,b}-{view}-{phone,desktop}.png`). The `prototypes` Playwright project compares them (see [browser-e2e.md](../development/browser-e2e.md)).
- **Refreshing baselines.** Refresh them only after an intentional prototype change, and review each changed image.
