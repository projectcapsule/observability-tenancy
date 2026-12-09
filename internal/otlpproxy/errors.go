// Copyright 2026 Peak Scale
// SPDX-License-Identifier: Apache-2.0

package otlpproxy

import (
	"encoding/base64"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func writeError(w http.ResponseWriter, r *http.Request, httpCode int, code codes.Code, message string) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	grpc := strings.HasPrefix(contentType, contentTypeGRPC)
	s := status.New(code, message)

	if httpCode == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "1")

		if detailed, err := s.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(time.Second)}); err == nil {
			s = detailed
		}
	}

	if grpc {
		w.Header().Set("Content-Type", contentTypeGRPC)
		w.Header().Set("Grpc-Status", strconv.FormatUint(uint64(code), 10))
		w.Header().Set("Grpc-Message", url.PathEscape(message))

		if httpCode == http.StatusTooManyRequests {
			data, _ := proto.Marshal(s.Proto())
			w.Header().Set("Grpc-Status-Details-Bin", base64.RawStdEncoding.EncodeToString(data))
		}

		w.WriteHeader(http.StatusOK)

		return
	}

	var data []byte

	if contentType == contentTypeProtobuf {
		w.Header().Set("Content-Type", contentType)

		data, _ = proto.Marshal(s.Proto())
	} else {
		w.Header().Set("Content-Type", contentTypeJSON)

		data, _ = protojson.Marshal(s.Proto())
	}

	if httpCode == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}

	w.WriteHeader(httpCode)
	_, _ = w.Write(data)
}
