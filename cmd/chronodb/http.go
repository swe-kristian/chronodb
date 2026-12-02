// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

func urlEscape(s string) string { return url.QueryEscape(s) }

func httpGet(rawURL string) ([]byte, int, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func readAll(resp *http.Response) ([]byte, error) { return io.ReadAll(resp.Body) }

func prettyJSON(body []byte) string {
	var out bytes.Buffer
	if err := json.Indent(&out, body, "", "  "); err != nil {
		return string(body)
	}
	return out.String()
}

func jsonUnmarshalLine(line string, v any) error { return json.Unmarshal([]byte(line), v) }

func jsonMarshalBatches(v any) ([]byte, error) { return json.Marshal(v) }

func durationString(d time.Duration) string { return fmt.Sprint(d) }
