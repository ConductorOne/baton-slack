package slackapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/conductorone/baton-sdk/pkg/uhttp"
)

const (
	PageSizeDefault = 100

	ScimVersionV2 = "v2"
	ScimVersionV1 = "v1"

	teamIDKey = "team_id"
	userIDKey = "user_id"
	cursorKey = "cursor"
)

// Config holds everything New needs. Only HTTPClient is required; a method
// whose token is empty sends an empty bearer token and Slack answers not_authed.
type Config struct {
	HTTPClient *http.Client
	// UserToken is an admin's user token (xoxp): SCIM, admin.* and usergroups.users.update.
	UserToken string
	// BotToken is the app's bot token (xoxb): workspace-scoped reads.
	BotToken string
	// EnterpriseID is the Grid org ID. Only enterprise role assignment needs it.
	EnterpriseID string
	// Gov points the client at GovSlack (slack-gov.com) and SCIM v1.
	Gov bool
	// BaseURL replaces the Web API host, and the SCIM host too unless it is one
	// of Slack's own hosts: Slack serves SCIM only from api.slack.com
	// (api.slack-gov.com on GovSlack). A slack-gov.com BaseURL implies Gov.
	BaseURL string
}

type Client struct {
	baseScimUrl  *url.URL
	baseUrl      *url.URL
	token        string
	enterpriseID string
	botToken     string
	scimVersion  string
	wrapper      *uhttp.BaseHttpClient
}

func New(cfg Config) (*Client, error) {
	if cfg.HTTPClient == nil {
		return nil, errors.New("slackapi: HTTPClient is required")
	}

	apiURL := baseUrl
	if cfg.Gov {
		apiURL = baseGovUrl
	}
	if cfg.BaseURL != "" {
		// slack-go takes the same --base-url ending in /api/, while this client adds /api itself.
		apiURL = strings.TrimSuffix(strings.TrimRight(cfg.BaseURL, "/"), "/api")
	}

	parsedAPIURL, err := url.Parse(apiURL)
	if err != nil {
		return nil, err
	}
	if parsedAPIURL.Scheme == "" || parsedAPIURL.Host == "" {
		return nil, errors.New("slackapi: BaseURL needs a scheme and host, like https://slack.example")
	}
	host := parsedAPIURL.Hostname()
	onGovHost := isHostUnder(host, "slack-gov.com")
	scimURL, scimVersion := baseScimUrl, ScimVersionV2
	if cfg.Gov || onGovHost {
		scimURL, scimVersion = baseGovScimUrl, ScimVersionV1
	}
	if !onGovHost && !isHostUnder(host, "slack.com") {
		scimURL = apiURL
	}
	parsedScimURL, err := url.Parse(scimURL)
	if err != nil {
		return nil, err
	}

	// uhttp stores a no-cache GET too. Keying on Cache-Control keeps isGroupMember's
	// pre-change read from being served to a later GetIDPGroup.
	wrapper, err := uhttp.NewBaseHttpClientWithContext(context.Background(), cfg.HTTPClient, uhttp.WithCacheKeyHeaders("Cache-Control"))
	if err != nil {
		return nil, fmt.Errorf("slackapi: creating the HTTP client: %w", err)
	}

	return &Client{
		baseUrl:      parsedAPIURL,
		baseScimUrl:  parsedScimURL,
		token:        cfg.UserToken,
		enterpriseID: cfg.EnterpriseID,
		botToken:     cfg.BotToken,
		scimVersion:  scimVersion,
		wrapper:      wrapper,
	}, nil
}

func isHostUnder(host, domain string) bool {
	return strings.EqualFold(host, domain) || strings.HasSuffix(strings.ToLower(host), "."+domain)
}

// NewClient is New with positional arguments. token is the user token.
func NewClient(
	httpClient *http.Client,
	token string,
	botToken string,
	enterpriseID string,
	govEnv bool,
	baseURLOverride string,
) (*Client, error) {
	return New(Config{
		HTTPClient:   httpClient,
		UserToken:    token,
		BotToken:     botToken,
		EnterpriseID: enterpriseID,
		Gov:          govEnv,
		BaseURL:      baseURLOverride,
	})
}
