# CHANGELOG

## 1.5.0

01-Jan-2027

1. Switch container image to `dhi.io/alpine-base` (Docker Hardened Images) to reduce CVEs.
2. Add `yq` and `jq` to align with the documentation.

## 1.4.0

30-Dec-2026

1. In helm values, rename role `appDev` -> `appdev` for consistency.
2. Add `clientOptions.k9sSkin` to Helm values to align _K9s_ skin with _ttyd_ terminal theme.
3. Finalize all documentation.

## 1.3.2

20-Dec-2026

1. Add a quickstart to the Helm README.

## 1.3.1

20-Dec-2026

1. Alpine 3.25.1 (really, this time)

## 1.3.0

20-Dec-2026

1. Alpine 3.25.1 (didn't work)

## 1.2.0

20-Dec-2026

1. Improve documentation

## 1.1.0

17-Dec-2026

1. Update RBAC
2. Move chart tests to helm-unittest

## 1.0.0

16-Dec-2026

1. Early pre-release
