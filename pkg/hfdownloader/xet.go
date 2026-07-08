// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

//go:build xet

// Package-local xet download support, compiled only with `-tags xet`.
//
// This binds the xet-core C ABI (hf_xet.h from the xet_capi crate) via cgo and
// reconstructs xet-backed files through the xet protocol instead of a plain
// HTTP GET. Header and library paths are supplied by CGO_CFLAGS / CGO_LDFLAGS
// (see scripts/build-xet.sh), so the #cgo preamble stays portable.
package hfdownloader

/*
#include <stdlib.h>
#include <hf_xet.h>
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"
	"unsafe"
)

// xetEnabled reports that the xet download path is compiled in.
const xetEnabled = true

var (
	xetSession     *C.XetSession
	xetSessionOnce sync.Once
	xetSessionErr  error
)

// xetGetSession lazily creates a single process-wide xet session. Sessions own
// no auth (that comes per-group from the AuthConfig), so one is enough.
func xetGetSession() (*C.XetSession, error) {
	xetSessionOnce.Do(func() {
		var sess *C.XetSession
		var cerr *C.XetError
		if st := C.xet_session_new(&sess, &cerr); st != C.XetStatus_XetOk {
			xetSessionErr = xetErr("xet_session_new", st, cerr)
			return
		}
		xetSession = sess
	})
	return xetSession, xetSessionErr
}

// xetErr turns a failing status + optional XetError into a Go error and frees
// the XetError. Safe to call with a nil cerr.
func xetErr(op string, st C.XetStatus, cerr *C.XetError) error {
	msg := ""
	if cerr != nil {
		msg = C.GoString(C.xet_error_message(cerr))
		C.xet_error_free(cerr)
	}
	if msg == "" {
		msg = fmt.Sprintf("status %d", int(st))
	}
	return fmt.Errorf("%s: %s", op, msg)
}

// isHex64 reports whether s is exactly 64 lowercase/uppercase hex chars.
func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// downloadXet reconstructs a xet-backed file to dst using the xet-core C API.
// It builds a per-file download group with token-refresh auth derived from
// (endpoint, repo, commit), polls to completion while emitting progress, and
// aborts cleanly on ctx cancellation. On any error it removes a partial dst so
// the caller's HTTP fallback starts from a clean slate.
func downloadXet(ctx context.Context, cfg Settings, job Job, it PlanItem, commit, dst string, emit func(ProgressEvent)) error {
	sess, err := xetGetSession()
	if err != nil {
		return err
	}

	repoType := "models"
	if job.IsDataset {
		repoType = "datasets"
	}
	endpoint := getEndpoint(cfg.Endpoint)
	tokenURL := fmt.Sprintf("%s/api/%s/%s/xet-read-token/%s", endpoint, repoType, job.Repo, commit)

	cTokenURL := C.CString(tokenURL)
	defer C.free(unsafe.Pointer(cTokenURL))

	// Only token_refresh_url is set; the CAS endpoint is taken from the token
	// response's casUrl. Setting authCfg.endpoint would override casUrl and send
	// reconstruction requests to the wrong host.
	var authCfg C.XetAuthConfig
	authCfg.token_refresh_url = cTokenURL

	// Add an Authorization header for the token-refresh request when a token is
	// configured. The header array is allocated in C memory so authCfg holds no
	// Go pointers (cgo forbids passing Go memory containing Go pointers to C).
	if cfg.Token != "" {
		cKey := C.CString("Authorization")
		defer C.free(unsafe.Pointer(cKey))
		cVal := C.CString("Bearer " + cfg.Token)
		defer C.free(unsafe.Pointer(cVal))

		hdr := (*C.XetHeader)(C.malloc(C.size_t(unsafe.Sizeof(C.XetHeader{}))))
		defer C.free(unsafe.Pointer(hdr))
		hdr.key = cKey
		hdr.value = cVal
		authCfg.refresh_headers = hdr
		authCfg.refresh_header_count = C.uintptr_t(1)
	}

	// File descriptor: xet content hash + size, plus sha256 when known.
	cHash := C.CString(it.XetHash)
	defer C.free(unsafe.Pointer(cHash))
	var fi *C.XetFileInfo
	var cerr *C.XetError
	if isHex64(it.SHA256) {
		cSha := C.CString(it.SHA256)
		defer C.free(unsafe.Pointer(cSha))
		if st := C.xet_file_info_new_with_sha256(cHash, C.uint64_t(it.Size), cSha, &fi, &cerr); st != C.XetStatus_XetOk {
			return xetErr("xet_file_info_new_with_sha256", st, cerr)
		}
	} else {
		if st := C.xet_file_info_new(cHash, C.uint64_t(it.Size), &fi, &cerr); st != C.XetStatus_XetOk {
			return xetErr("xet_file_info_new", st, cerr)
		}
	}
	defer C.xet_file_info_free(fi)

	var group *C.XetFileDownloadGroup
	if st := C.xet_session_new_file_download_group(sess, &authCfg, &group, &cerr); st != C.XetStatus_XetOk {
		return xetErr("xet_session_new_file_download_group", st, cerr)
	}
	defer C.xet_file_download_group_free(group)

	cDst := C.CString(dst)
	defer C.free(unsafe.Pointer(cDst))
	var dl *C.XetFileDownload
	if st := C.xet_file_download_group_download_to_path(group, fi, cDst, &dl, &cerr); st != C.XetStatus_XetOk {
		_ = os.Remove(dst)
		return xetErr("xet_file_download_group_download_to_path", st, cerr)
	}
	defer C.xet_file_download_free(dl)

	var op *C.XetOp
	if st := C.xet_file_download_group_finish_start(group, &op, &cerr); st != C.XetStatus_XetOk {
		_ = os.Remove(dst)
		return xetErr("xet_file_download_group_finish_start", st, cerr)
	}
	defer C.xet_op_free(op)

	emitProgress := func() {
		var prog C.XetProgress
		if C.xet_file_download_group_progress(group, &prog) == C.XetStatus_XetOk {
			total := int64(prog.total_bytes)
			if total == 0 {
				total = it.Size
			}
			emit(ProgressEvent{
				Event:      "file_progress",
				Path:       it.RelativePath,
				Downloaded: int64(prog.total_bytes_completed),
				Total:      total,
			})
		}
	}

	for {
		select {
		case <-ctx.Done():
			var aerr *C.XetError
			C.xet_file_download_group_abort(group, &aerr)
			if aerr != nil {
				C.xet_error_free(aerr)
			}
			_ = os.Remove(dst)
			return ctx.Err()
		default:
		}

		switch C.xet_op_poll(op) {
		case C.XetPollState_XetPollReady:
			var report *C.XetDownloadGroupReportHandle
			var terr *C.XetError
			if C.xet_op_take_download_report(op, &report, &terr) == C.XetStatus_XetOk {
				C.xet_download_group_report_free(report)
			} else if terr != nil {
				C.xet_error_free(terr)
			}
			emit(ProgressEvent{Event: "file_progress", Path: it.RelativePath, Downloaded: it.Size, Total: it.Size})
			return nil
		case C.XetPollState_XetPollError:
			var terr *C.XetError
			C.xet_op_take_error(op, &terr)
			_ = os.Remove(dst)
			return xetErr("xet download", C.XetStatus_XetErr, terr)
		default: // pending
			emitProgress()
			if !sleepCtx(ctx, 100*time.Millisecond) {
				continue // ctx cancelled; the select above handles the abort
			}
		}
	}
}
