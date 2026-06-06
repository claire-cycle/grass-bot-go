package worker

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"strings"

	"grass-go/internal/proxy"
)

type HTTPRequestData struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type HTTPResponseData struct {
	URL        string            `json:"url"`
	Status     int               `json:"status"`
	StatusText string            `json:"status_text"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
}

func ExecuteHTTPViaProxy(dialer *proxy.SOCKS5Dialer, reqData HTTPRequestData) HTTPResponseData {
	client := &http.Client{
		Transport: dialer.HTTPTransport(),
	}

	var bodyReader io.Reader
	if reqData.Body != "" {
		decoded, err := base64.StdEncoding.DecodeString(reqData.Body)
		if err == nil {
			bodyReader = bytes.NewReader(decoded)
		}
	}

	method := reqData.Method
	if method == "" {
		method = "GET"
	}

	req, err := http.NewRequest(method, reqData.URL, bodyReader)
	if err != nil {
		return errorResponse(reqData.URL)
	}

	for k, v := range reqData.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("accept-encoding", "gzip, deflate, br")

	resp, err := client.Do(req)
	if err != nil {
		return errorResponse(reqData.URL)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return errorResponse(reqData.URL)
	}

	bodyBase64 := base64.StdEncoding.EncodeToString(bodyBytes)

	headers := make(map[string]string)
	excludeHeaders := map[string]bool{
		"content-encoding":  true,
		"transfer-encoding": true,
		"connection":        true,
	}
	for key, values := range resp.Header {
		lower := strings.ToLower(key)
		if excludeHeaders[lower] {
			continue
		}
		if lower == "set-cookie" {
			headers["Set-Cookie"] = strings.Join(values, ", ")
		} else {
			headers[lower] = strings.Join(values, ", ")
		}
	}

	return HTTPResponseData{
		URL:        reqData.URL,
		Status:     resp.StatusCode,
		StatusText: "",
		Headers:    headers,
		Body:       bodyBase64,
	}
}

func errorResponse(url string) HTTPResponseData {
	return HTTPResponseData{
		URL:        url,
		Status:     400,
		StatusText: "Bad Request",
		Headers:    map[string]string{},
		Body:       "",
	}
}
