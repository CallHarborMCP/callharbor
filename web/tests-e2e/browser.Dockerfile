# The browser that renders the visual regression and README screenshot projects.
# Only this FROM line is read, by web/tests-e2e/browser-server.sh. It is pinned by
# digest so every run renders with the same Chromium and the same fonts, which is
# what makes committed pixel baselines reproducible on any host.
#
# The tag version must equal the installed @playwright/test version. The script
# checks that before it starts the container, and renovate.json groups both
# updates so they move together.
FROM mcr.microsoft.com/playwright:v1.66.1-noble@sha256:6e51ecafc37cbc4a35e851b5610767561f89e7f0de7d2e91032b74a24f854199
