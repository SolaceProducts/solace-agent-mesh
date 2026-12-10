// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"errors"
	"regexp"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var errorTypePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

func ValidErrorType(s string) bool { return errorTypePattern.MatchString(s) }

func ErrorTypeFromCode(code int, fallback string) string {
	if code == 0 {
		return fallback
	}
	return strconv.Itoa(code)
}

func SetError(span trace.Span, errType, text string) {
	desc := errType
	if text != "" && RecordsContent(span) {
		desc = Truncate(text)
	}
	span.SetStatus(codes.Error, desc)
	span.SetAttributes(attribute.String(AttrErrorType, errType))
}

func RecordError(span trace.Span, err error) {
	if err == nil || !RecordsContent(span) {
		return
	}
	span.RecordError(errors.New(Truncate(err.Error())))
}
