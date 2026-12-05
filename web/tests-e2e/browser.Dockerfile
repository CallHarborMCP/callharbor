# The browser that renders the visual regression and README screenshot projects.
# Only this FROM line is read, by web/tests-e2e/browser-server.sh. It is pinned by
# digest so every run renders with the same Chromium and the same fonts, which is
# what makes committed pixel baselines reproducible on any host.
#
# The tag version must equal the installed @playwright/test version. The script
# checks that before it starts the container, and renovate.json groups both
# updates so they move together.
FROM mcr.microsoft.com/playwright:v1.65.2-noble@sha256:d25b33f3d4d72b7cdc149823ebe8ced8df5d9cd2ceb543cfc92e1bfac071d2e5
