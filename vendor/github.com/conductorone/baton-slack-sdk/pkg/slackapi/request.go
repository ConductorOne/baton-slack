package slackapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/uhttp"
)

// toValues encodes a payload as form or query values. A []string becomes one
// key per element. Values of any other type are dropped.
func toValues(payload map[string]any) string {
	params := url.Values{}
	for key, valueAny := range payload {
		switch value := valueAny.(type) {
		case string:
			params.Add(key, value)
		case int:
			params.Add(key, strconv.Itoa(value))
		case bool:
			params.Add(key, strconv.FormatBool(value))
		case []string:
			for _, str := range value {
				params.Add(key, str)
			}
		default:
			continue
		}
	}
	return params.Encode()
}

func (c *Client) getUrl(path string, queryParameters map[string]any, useScim bool) *url.URL {
	base := c.baseUrl
	if useScim {
		base = c.baseScimUrl
	}
	output := base.JoinPath(path) //nolint:gosec // path is a package constant or comes from scimResourceURL, which rejects IDs with "/", "." or "..".
	output.RawQuery = toValues(queryParameters)
	return output
}

func WithBearerToken(token string) uhttp.RequestOption {
	return uhttp.WithBearerToken(token)
}

func (c *Client) tokenFor(useBotToken bool) string {
	if useBotToken {
		return c.botToken
	}
	return c.token
}

func (c *Client) post(
	ctx context.Context,
	path string,
	target any,
	payload map[string]any,
	useBotToken bool,
) (*v2.RateLimitDescription, error) {
	return c.doRequest(
		ctx,
		http.MethodPost,
		c.getUrl(path, nil, false),
		target,
		WithBearerToken(c.tokenFor(useBotToken)),
		uhttp.WithFormBody(toValues(payload)),
	)
}

func (c *Client) postJSON(
	ctx context.Context,
	path string,
	target any,
	payload any,
	useBotToken bool,
) (*v2.RateLimitDescription, error) {
	return c.doRequest(
		ctx,
		http.MethodPost,
		c.getUrl(path, nil, false),
		target,
		WithBearerToken(c.tokenFor(useBotToken)),
		uhttp.WithJSONBody(payload),
	)
}

// doRequest sends the request, decodes a JSON body into target and turns a
// Slack {"ok":false} body into a gRPC status error. It logs no response body
// or URL itself: bodies carry names and emails, and SCIM paths carry user IDs.
func (c *Client) doRequest(
	ctx context.Context,
	method string,
	requestURL *url.URL,
	target any,
	options ...uhttp.RequestOption,
) (*v2.RateLimitDescription, error) {
	options = append(options, uhttp.WithAcceptJSONHeader())
	request, err := c.wrapper.NewRequest(ctx, method, requestURL, options...)
	if err != nil {
		return nil, fmt.Errorf("creating HTTP request: %w", err)
	}

	var ratelimitData v2.RateLimitDescription
	response, err := c.wrapper.Do(request, uhttp.WithRatelimitData(&ratelimitData))
	if err != nil {
		return &ratelimitData, withSlackErrorCode(err, response)
	}
	defer response.Body.Close()

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		return &ratelimitData, fmt.Errorf("reading response body: %w", err)
	}

	if response.StatusCode == http.StatusNoContent || len(bodyBytes) == 0 {
		return &ratelimitData, nil
	}

	if err := json.Unmarshal(bodyBytes, target); err != nil {
		return &ratelimitData, fmt.Errorf("unmarshaling %s response (status %d, %d bytes): %w", method, response.StatusCode, len(bodyBytes), err)
	}

	if response.StatusCode == http.StatusOK {
		if err := ErrorWithGrpcCodeFromBytes(bodyBytes); err != nil {
			return &ratelimitData, err
		}
	}

	return &ratelimitData, nil
}

// slackErrorCode matches Slack's error codes, such as missing_schema_element.
// A body field that doesn't match is left out of the error: it could hold user data.
var slackErrorCode = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// withSlackErrorCode adds the error code from a non-2xx body ("detail" for
// SCIM, "error" for the Web API) to err, keeping its gRPC code.
func withSlackErrorCode(err error, response *http.Response) error {
	if response == nil || response.Body == nil {
		return err
	}
	defer response.Body.Close()
	// With BATON_DEBUG_PRINT_RESPONSE_BODY set, uhttp also prints this body once read.
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4096))
	if readErr != nil {
		return err
	}
	var e struct {
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return err
	}
	for _, code := range []string{e.Detail, e.Error} {
		if slackErrorCode.MatchString(code) {
			return fmt.Errorf("%w (slack: %s)", err, code)
		}
	}
	return err
}
