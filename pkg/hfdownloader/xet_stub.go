// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

//go:build !xet

package hfdownloader

import (
	"context"
	"errors"
)

// xetEnabled reports whether the xet download path was compiled in. It is false
// in the default (pure-Go) build and true only when built with `-tags xet`.
const xetEnabled = false

// errXetUnavailable is returned by the stub downloadXet so callers can detect
// that xet was not compiled in and fall back to HTTP.
var errXetUnavailable = errors.New("xet support not built (rebuild with -tags xet)")

// downloadXet is a no-op in the default build. The real implementation lives in
// xet.go behind the `xet` build tag.
func downloadXet(_ context.Context, _ Settings, _ Job, _ PlanItem, _, _ string, _ func(ProgressEvent)) error {
	return errXetUnavailable
}
