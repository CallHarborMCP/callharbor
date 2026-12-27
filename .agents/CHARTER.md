# CallHarbor project charter

CallHarbor is a production-grade, lightweight, self-hosted, multi-user platform for autonomous outbound AI telephone calls, with a complete WebGUI and remote MCP integration.

The product and engineering contracts define its capabilities and invariants. GitHub issues define authorized changes and their acceptance criteria; agents choose and verify the implementation within those boundaries. Release publication requirements are in `RELEASE_QUALITY.md`. Do not turn a feature into a prototype, silently defer acceptance criteria, weaken product requirements, or claim success without evidence.

Keep a Go modular monolith with embedded React, SQLite and a single production container. Maintain independent telephony and voice protocol interfaces; do not require an additional paid planning model or an external runtime. See PRODUCT_SCOPE.md and ARCHITECTURE.md for the current product design.

Owner-authorized issues can explicitly evolve product contracts. Keep the affected contracts and lock manifest consistent with the approved change in the same reviewed PR.

## Audience

Self-hosted operators who run the container; end users who place calls and read their results through the WebGUI or MCP; administrators who manage accounts and policy; and contributors and coding agents who change the code. Public user, operator and developer documentation is in `docs/`.

## Ownership

The project owner decides product scope, security requirements and changes to locked contracts. Under `GOVERNANCE.md`, the owner is the sole maintainer. Engineering choices inside an authorized issue are made in the pull request after independent review. No agent decision counts as owner authorization.

Boundaries are in `PRODUCT_SCOPE.md`, under "Current product boundaries".
