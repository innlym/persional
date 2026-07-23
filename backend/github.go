package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
)

const (
	defaultGitHubUsersURL = "https://api.github.com/users"
	githubRequestTimeout  = 7 * time.Second
	githubTokenCacheTTL   = 5 * time.Minute
)

type githubUser struct {
	Login       string  `json:"login"`
	Name        *string `json:"name"`
	Bio         *string `json:"bio"`
	AvatarURL   string  `json:"avatar_url"`
	HTMLURL     string  `json:"html_url"`
	Company     *string `json:"company"`
	Location    *string `json:"location"`
	Blog        *string `json:"blog"`
	Email       *string `json:"email"`
	PublicRepos int     `json:"public_repos"`
	Followers   int     `json:"followers"`
	Following   int     `json:"following"`
}

func (u githubUser) saveRequest() saveUserRequest {
	return saveUserRequest{
		GitHubUsername: u.Login,
		Name:           stringValue(u.Name),
		Bio:            stringValue(u.Bio),
		AvatarURL:      u.AvatarURL,
		ProfileURL:     u.HTMLURL,
		Company:        stringValue(u.Company),
		Location:       stringValue(u.Location),
		Blog:           stringValue(u.Blog),
		Email:          stringValue(u.Email),
	}
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

type githubLookup interface {
	lookup(context.Context, string) (githubUser, error)
}

type githubAPIError struct {
	StatusCode int
}

func (e *githubAPIError) Error() string {
	return fmt.Sprintf("GitHub API returned status %d", e.StatusCode)
}

type tokenProvider interface {
	token(context.Context) (string, error)
}

type staticTokenProvider string

func (p staticTokenProvider) token(context.Context) (string, error) {
	return string(p), nil
}

type ssmGetParameterAPI interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
}

type ssmTokenProvider struct {
	client        ssmGetParameterAPI
	parameterName string
	cacheTTL      time.Duration

	mu        sync.Mutex
	cached    string
	expiresAt time.Time
}

func (p *ssmTokenProvider) token(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cached != "" && time.Now().Before(p.expiresAt) {
		return p.cached, nil
	}

	output, err := p.client.GetParameter(ctx, &ssm.GetParameterInput{
		Name:           aws.String(p.parameterName),
		WithDecryption: aws.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("read GitHub access token from SSM: %w", err)
	}
	if output.Parameter == nil || output.Parameter.Value == nil || strings.TrimSpace(*output.Parameter.Value) == "" {
		return "", fmt.Errorf("GitHub access token parameter is empty")
	}

	p.cached = strings.TrimSpace(*output.Parameter.Value)
	p.expiresAt = time.Now().Add(p.cacheTTL)
	return p.cached, nil
}

func newGitHubTokenProvider(ctx context.Context) (tokenProvider, error) {
	if token := strings.TrimSpace(os.Getenv("GITHUB_ACCESS_TOKEN")); token != "" {
		return staticTokenProvider(token), nil
	}

	parameterName := strings.TrimSpace(os.Getenv("GITHUB_TOKEN_PARAMETER_NAME"))
	if parameterName == "" {
		return nil, fmt.Errorf("GITHUB_TOKEN_PARAMETER_NAME is required when GITHUB_ACCESS_TOKEN is not set")
	}

	region := envOrDefault("AWS_REGION", os.Getenv("AWS_DEFAULT_REGION"))
	config, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config for SSM: %w", err)
	}
	return &ssmTokenProvider{
		client:        ssm.NewFromConfig(config),
		parameterName: parameterName,
		cacheTTL:      githubTokenCacheTTL,
	}, nil
}

type githubHTTPClient struct {
	httpClient    *http.Client
	usersEndpoint string
	tokens        tokenProvider
}

func newGitHubHTTPClient(tokens tokenProvider) *githubHTTPClient {
	return &githubHTTPClient{
		httpClient:    &http.Client{Timeout: githubRequestTimeout},
		usersEndpoint: defaultGitHubUsersURL,
		tokens:        tokens,
	}
}

func (c *githubHTTPClient) lookup(ctx context.Context, username string) (githubUser, error) {
	token, err := c.tokens.token(ctx)
	if err != nil {
		return githubUser{}, err
	}

	endpoint := strings.TrimRight(c.usersEndpoint, "/") + "/" + url.PathEscape(username)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubUser{}, fmt.Errorf("create GitHub request: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("User-Agent", "personal-page-backend")

	response, err := c.httpClient.Do(request)
	if err != nil {
		return githubUser{}, fmt.Errorf("request GitHub user: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return githubUser{}, &githubAPIError{StatusCode: response.StatusCode}
	}

	var user githubUser
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxRequestBody))
	if err := decoder.Decode(&user); err != nil {
		return githubUser{}, fmt.Errorf("decode GitHub user: %w", err)
	}
	if user.Login == "" {
		return githubUser{}, fmt.Errorf("GitHub returned an invalid user")
	}
	return user, nil
}
