# The browser that renders the visual regression and README screenshot projects.
# Only this FROM line is read, by web/tests-e2e/browser-server.sh. It is pinned by
# digest so every run renders with the same Chromium and the same fonts, which is
# what makes committed pixel baselines reproducible on any host.
#
# The tag version must equal the installed @playwright/test version. The script
# checks that before it starts the container, and renovate.json groups both
# updates so they move together.
FROM mcr.microsoft.com/playwright:v1.65.1-noble@sha256:1507cbfc550a63a6b7396791ca4f00df17beb56342d2447b3f106c306f525579
