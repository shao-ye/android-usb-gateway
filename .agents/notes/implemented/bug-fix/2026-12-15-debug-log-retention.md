# Agent Note: Make core debug logging opt-in and bounded

Status: implemented

## Problem

sing-box 在 `info` 级别持续写入 `/data/local/tmp/s8-gateway.log` 时，实机日志曾增长到约 88 GiB，用尽存储。只截断文件无法让运行中的核心停止写入。关闭日志后若 CPU 仍居高不下，应独立检查[网关监听端口回连](2026-12-14-gateway-listener-loops.md)。

## Decision

Add a persistent `s8-debug.conf` switch with `ENABLED=0` by default. The Web panel exposes the switch under Live logs; changing it restarts the affected cores so disabled output goes to `/dev/null`. Enabled output is written through a synchronized writer with one shared 5 GiB budget for all managed `s8-*.log*` files. Writers rotate at day boundaries, remove files older than 72 hours, and discard output after the shared budget is exhausted. The Magisk watchdog has a shell fallback for startup-time output, daily rotation, three-day cleanup, and total-size cleanup.

## Alternatives considered

- **Only truncate the existing log** — leaves the running file descriptor attached and the file immediately grows again.
- **Keep a separate 5 GiB quota per core** — can consume 10 GiB or more and does not satisfy the device storage requirement.
- **Leave logging always enabled at `info`** — reproduces the original disk-write and heat failure when the gateway is idle or attached to a vehicle.

## Consequences

- **Benefits**: normal operation performs no core log writes; debugging is explicit; all managed logs share a hard 5 GiB process budget and three-day retention; the panel reports the aggregate current size.
- **Costs and limits**: enabling logging restarts sing-box/Xray; output after the shared cap is intentionally discarded; the watchdog fallback uses a conservative 2 GiB stream cap per optional core while the Go panel writer enforces the aggregate budget precisely.

## Verification

Go tests (41 tests across 8 packages), `go vet ./...`, `bash -n magisk-module/service.sh`, and `git diff --check` pass. On the connected Android 13 phone, the new panel and service were hot-deployed, the previous approximately 97 GiB file was cleared after old processes stopped, the control file reports `ENABLED=0`, and the four active log files stayed at 0 bytes over a three-second check. The battery temperature observed during the check was 29.0°C, down from 36.0°C before log suppression.
