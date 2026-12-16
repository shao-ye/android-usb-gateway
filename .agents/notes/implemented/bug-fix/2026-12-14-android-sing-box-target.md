# Agent Note: Build the sing-box release core for Android

Status: implemented

## Problem

The Magisk release package includes the upstream `linux-arm64` sing-box executable, but Android uses Bionic rather than glibc. The Linux executable requests `/lib/ld-linux-aarch64.so.1`, which is absent on Android; the service and panel therefore cannot start or validate it, and the watchdog repeatedly retries the unusable binary.

## Decision

The release workflow pins Go 1.27.4 and builds the pinned sing-box source tag as `android/arm64` with the Android NDK at API 28, CGO enabled, and sing-box's upstream default build tags, then packages that build artifact. Go 1.24.7 cannot compile the pinned Tailscale dependency's `reflect.TypeAssert` use. The default build tags retain the Naive outbound and link its Android Cronet library into the binary.

The service exports `ENABLE_DEPRECATED_MISSING_DOMAIN_RESOLVER=true` so existing saved sing-box 1.13.21 configurations without a default domain resolver remain loadable. Fresh-install configuration sets `route.default_domain_resolver` to the existing `dns_direct` server. The compatibility environment variable must be revisited before upgrading sing-box to a version that removes this deprecated-option escape hatch.

## Alternatives considered

- **Keep packaging the upstream Linux ARM64 release** — avoids a source build and uses the upstream release artifact, but the live Android device confirms its glibc loader cannot run on Bionic.
- **Use a CGO-disabled Android build without the Naive feature tag** — produces a valid Android binary with a simpler cross-build, but drops a proxy protocol enabled by sing-box's default release tags.
- **Patch the binary on each affected phone** — restores a single installation quickly, but leaves every future release package with the incompatible Linux binary.

## Consequences

- **Benefits**: release artifacts use Android's loader and ABI, preserve the upstream default feature set, and include a resolver in the fresh-install template.
- **Costs and limits**: CI installs a pinned Android NDK and compiles sing-box from source; older saved configurations rely on the deprecated compatibility variable until migrated, so bumping sing-box requires checking that variable and the resolver migration together.

## Verification

The Android/arm64 CGO build uses Go 1.27.4 and checks the ELF architecture and `/system/bin/linker64` interpreter before artifact upload. The release job consumes this artifact rather than downloading a Linux binary. On the repaired Android 13 device, sing-box 1.13.21 reports version successfully, the active configuration passes `sing-box check`, the service reports the core running, and the panel and Clash API respond.
