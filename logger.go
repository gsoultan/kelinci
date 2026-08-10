// Copyright 2022-2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>
// SPDX-License-Identifier: Apache-2.0

package kelinci

import (
	"io"
	"log/slog"
)

// nopLogger is the default for every component.
//
// The old code wrote to stdout with fmt.Println: unstructured, unsuppressable,
// and impossible to route anywhere. A library should say nothing until it is
// given somewhere to say it.
var nopLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

func orNopLogger(l *slog.Logger) *slog.Logger {
	if l == nil {
		return nopLogger
	}
	return l
}
