package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

type memoryStore struct {
	mu    sync.Mutex
	users []userProfile
}

type githubLookupFunc func(context.Context, string) (githubUser, error)

func (f githubLookupFunc) lookup(ctx context.Context, username string) (githubUser, error) {
	return f(ctx, username)
}

type queryPublisherFunc func(context.Context, queryMessage) error

func (f queryPublisherFunc) publish(ctx context.Context, message queryMessage) error {
	return f(ctx, message)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type ssmGetParameterFunc func(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)

func (f ssmGetParameterFunc) GetParameter(ctx context.Context, input *ssm.GetParameterInput, options ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
	return f(ctx, input, options...)
}

type snsPublishFunc func(context.Context, *sns.PublishInput, ...func(*sns.Options)) (*sns.PublishOutput, error)

func (f snsPublishFunc) Publish(ctx context.Context, input *sns.PublishInput, options ...func(*sns.Options)) (*sns.PublishOutput, error) {
	return f(ctx, input, options...)
}

func (s *memoryStore) save(_ context.Context, request saveUserRequest) (userProfile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	id, err := newID()
	if err != nil {
		return userProfile{}, false, err
	}
	user := profileFromRequest(id, request, now, now)
	s.users = append(s.users, user)
	return user, true, nil
}

func (s *memoryStore) createQuery(_ context.Context, username string) (userProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := newID()
	if err != nil {
		return userProfile{}, err
	}
	now := time.Now().UTC()
	task := userProfile{ID: id, GitHubUsername: username, Status: "pending", CreatedAt: now, UpdatedAt: now}
	s.users = append(s.users, task)
	return task, nil
}

func (s *memoryStore) startQuery(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id && s.users[i].Status == "pending" {
			s.users[i].Status = "processing"
			s.users[i].ErrorMessage = ""
			return true, nil
		}
	}
	return false, nil
}

func (s *memoryStore) completeQuery(_ context.Context, id string, request saveUserRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id {
			s.users[i] = profileFromRequest(id, request, s.users[i].CreatedAt, time.Now().UTC())
			return nil
		}
	}
	return errors.New("query not found")
}

func (s *memoryStore) failQuery(_ context.Context, id, message string, final bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id {
			s.users[i].Status = "pending"
			if final {
				s.users[i].Status = "failed"
			}
			s.users[i].ErrorMessage = message
			return nil
		}
	}
	return errors.New("query not found")
}

func (s *memoryStore) list(_ context.Context) ([]userProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	users := make([]userProfile, len(s.users))
	copy(users, s.users)
	return users, nil
}

func (s *memoryStore) update(_ context.Context, id string, request saveUserRequest) (userProfile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id {
			s.users[i] = profileFromRequest(id, request, s.users[i].CreatedAt, time.Now().UTC())
			return s.users[i], true, nil
		}
	}
	return userProfile{}, false, nil
}

func (s *memoryStore) delete(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].ID == id {
			s.users = append(s.users[:i], s.users[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (s *memoryStore) ping(context.Context) error {
	return nil
}

func profileFromRequest(id string, request saveUserRequest, createdAt, updatedAt time.Time) userProfile {
	return userProfile{
		ID:             id,
		GitHubUsername: request.GitHubUsername,
		Name:           request.Name,
		Bio:            request.Bio,
		AvatarURL:      request.AvatarURL,
		ProfileURL:     request.ProfileURL,
		Company:        request.Company,
		Location:       request.Location,
		Blog:           request.Blog,
		Email:          request.Email,
		Status:         "succeeded",
		CreatedAt:      createdAt,
		UpdatedAt:      updatedAt,
	}
}

func newTestAPI(t *testing.T) http.Handler {
	t.Helper()
	store := &memoryStore{users: make([]userProfile, 0)}
	return (&api{store: store, queries: queryPublisherFunc(func(context.Context, queryMessage) error { return nil }), allowedOrigin: "*"}).routes()
}

func TestLookupGitHubUserSubmitsTask(t *testing.T) {
	store := &memoryStore{users: make([]userProfile, 0)}
	var published queryMessage
	handler := (&api{store: store, queries: queryPublisherFunc(func(_ context.Context, message queryMessage) error {
		published = message
		return nil
	}), allowedOrigin: "*"}).routes()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/github/profile", bytes.NewBufferString(`{"username":"octocat"}`)))
	if response.Code != http.StatusAccepted {
		t.Fatalf("POST status = %d, want %d; body = %s", response.Code, http.StatusAccepted, response.Body.String())
	}
	var result struct {
		Message string      `json:"message"`
		Task    userProfile `json:"task"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatalf("decode lookup response: %v", err)
	}
	if result.Message != "任务已提交" || result.Task.Status != "pending" || published.TaskID != result.Task.ID || published.Username != "octocat" {
		t.Fatalf("unexpected task response=%+v published=%+v", result, published)
	}
}

func TestSNSQueryPublisherRoutesMessageToConfiguredLane(t *testing.T) {
	var published *sns.PublishInput
	publisher := &snsQueryPublisher{
		client: snsPublishFunc(func(_ context.Context, input *sns.PublishInput, _ ...func(*sns.Options)) (*sns.PublishOutput, error) {
			published = input
			return &sns.PublishOutput{}, nil
		}),
		topicARN: "arn:aws:sns:ap-southeast-1:123456789012:queries",
		lane:     queryLaneGreen,
	}

	message := queryMessage{TaskID: "task-1", Username: "octocat"}
	if err := publisher.publish(context.Background(), message); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if published == nil {
		t.Fatal("SNS Publish was not called")
	}
	attribute, ok := published.MessageAttributes["worker_lane"]
	if !ok || aws.ToString(attribute.DataType) != "String" || aws.ToString(attribute.StringValue) != queryLaneGreen {
		t.Fatalf("worker_lane attribute = %+v", attribute)
	}
	var body queryMessage
	if err := json.Unmarshal([]byte(aws.ToString(published.Message)), &body); err != nil {
		t.Fatalf("decode published message: %v", err)
	}
	if body != message {
		t.Fatalf("published message = %+v, want %+v", body, message)
	}
}

func TestNewQueryQueueRejectsInvalidLane(t *testing.T) {
	t.Setenv("QUERY_TOPIC_ARN", "arn:aws:sns:ap-southeast-1:123456789012:queries")
	t.Setenv("QUERY_QUEUE_URL", "https://sqs.ap-southeast-1.amazonaws.com/123456789012/queries")
	t.Setenv("QUERY_LANE", "candidate")

	_, _, err := newQueryQueue(context.Background(), &memoryStore{}, nil)
	if err == nil || err.Error() != "QUERY_LANE must be blue or green when the AWS query queue is configured" {
		t.Fatalf("newQueryQueue error = %v", err)
	}
}

func TestProcessQueryMapsNotFoundToFailedTask(t *testing.T) {
	disableQuerySimulation(t)
	lookup := githubLookupFunc(func(context.Context, string) (githubUser, error) {
		return githubUser{}, &githubAPIError{StatusCode: http.StatusNotFound}
	})
	store := &memoryStore{}
	task, _ := store.createQuery(context.Background(), "missing-user")
	if err := processQuery(context.Background(), store, lookup, queryMessage{TaskID: task.ID, Username: "missing-user"}, true); err == nil {
		t.Fatal("processQuery error = nil")
	}
	users, _ := store.list(context.Background())
	if users[0].Status != "failed" || users[0].ErrorMessage != "未找到该 GitHub 用户" {
		t.Fatalf("task = %+v", users[0])
	}
}

func TestProcessQueryCompletesTask(t *testing.T) {
	disableQuerySimulation(t)
	name := "The Octocat"
	lookup := githubLookupFunc(func(_ context.Context, username string) (githubUser, error) {
		return githubUser{Login: username, Name: &name, AvatarURL: "https://example.com/avatar.png", HTMLURL: "https://github.com/octocat"}, nil
	})
	store := &memoryStore{}
	task, _ := store.createQuery(context.Background(), "octocat")
	if err := processQuery(context.Background(), store, lookup, queryMessage{TaskID: task.ID, Username: "octocat"}, false); err != nil {
		t.Fatalf("processQuery: %v", err)
	}
	users, _ := store.list(context.Background())
	if users[0].Status != "succeeded" || users[0].Name != name {
		t.Fatalf("task = %+v", users[0])
	}
}

func TestProcessQueryLeavesRetryableTaskPending(t *testing.T) {
	disableQuerySimulation(t)
	lookup := githubLookupFunc(func(context.Context, string) (githubUser, error) {
		return githubUser{}, errors.New("temporary network error")
	})
	store := &memoryStore{}
	task, _ := store.createQuery(context.Background(), "octocat")
	if err := processQuery(context.Background(), store, lookup, queryMessage{TaskID: task.ID, Username: "octocat"}, false); err == nil {
		t.Fatal("processQuery error = nil")
	}
	users, _ := store.list(context.Background())
	if users[0].Status != "pending" || users[0].ErrorMessage == "" {
		t.Fatalf("task = %+v", users[0])
	}
}

func TestProcessQuerySimulatesFailureBeforeGitHubLookup(t *testing.T) {
	previousDelay := queryProcessingDelay
	previousFailure := shouldSimulateQueryFailure
	queryProcessingDelay = 0
	shouldSimulateQueryFailure = func() bool { return true }
	t.Cleanup(func() {
		queryProcessingDelay = previousDelay
		shouldSimulateQueryFailure = previousFailure
	})

	lookupCalled := false
	lookup := githubLookupFunc(func(context.Context, string) (githubUser, error) {
		lookupCalled = true
		return githubUser{}, nil
	})
	store := &memoryStore{}
	task, _ := store.createQuery(context.Background(), "octocat")
	if err := processQuery(context.Background(), store, lookup, queryMessage{TaskID: task.ID, Username: "octocat"}, true); err == nil {
		t.Fatal("processQuery error = nil")
	}
	users, _ := store.list(context.Background())
	if lookupCalled || users[0].Status != "failed" || users[0].ErrorMessage != "模拟任务失败（50% 概率）" {
		t.Fatalf("lookupCalled = %v, task = %+v", lookupCalled, users[0])
	}
}

func disableQuerySimulation(t *testing.T) {
	t.Helper()
	previousDelay := queryProcessingDelay
	previousFailure := shouldSimulateQueryFailure
	queryProcessingDelay = 0
	shouldSimulateQueryFailure = func() bool { return false }
	t.Cleanup(func() {
		queryProcessingDelay = previousDelay
		shouldSimulateQueryFailure = previousFailure
	})
}

func TestLookupGitHubUserRejectsInvalidUsername(t *testing.T) {
	called := false
	handler := (&api{
		store:         &memoryStore{users: make([]userProfile, 0)},
		queries:       queryPublisherFunc(func(context.Context, queryMessage) error { called = true; return nil }),
		allowedOrigin: "*",
	}).routes()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/github/profile", bytes.NewBufferString(`{"username":"-invalid-"}`)))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("POST status = %d, want %d", response.Code, http.StatusBadRequest)
	}
	if called {
		t.Fatal("GitHub lookup was called for an invalid username")
	}
}

func TestSSMTokenProviderDecryptsAndCaches(t *testing.T) {
	calls := 0
	client := ssmGetParameterFunc(func(_ context.Context, input *ssm.GetParameterInput, _ ...func(*ssm.Options)) (*ssm.GetParameterOutput, error) {
		calls++
		if aws.ToString(input.Name) != "/personal-page/dev/github-access-token" {
			t.Fatalf("parameter name = %q", aws.ToString(input.Name))
		}
		if !aws.ToBool(input.WithDecryption) {
			t.Fatal("WithDecryption is false")
		}
		return &ssm.GetParameterOutput{
			Parameter: &types.Parameter{Value: aws.String("  test-token  ")},
		}, nil
	})
	provider := &ssmTokenProvider{
		client:        client,
		parameterName: "/personal-page/dev/github-access-token",
		cacheTTL:      time.Minute,
	}

	for range 2 {
		token, err := provider.token(context.Background())
		if err != nil {
			t.Fatalf("read token: %v", err)
		}
		if token != "test-token" {
			t.Fatalf("token = %q, want trimmed token", token)
		}
	}
	if calls != 1 {
		t.Fatalf("GetParameter calls = %d, want 1", calls)
	}
}

func TestSaveAndListUsers(t *testing.T) {
	handler := newTestAPI(t)
	body := []byte(`{
		"github_username":"octocat",
		"name":"The Octocat",
		"bio":"GitHub mascot",
		"avatar_url":"https://github.com/images/error/octocat_happy.gif",
		"profile_url":"https://github.com/octocat",
		"company":"GitHub",
		"location":"San Francisco",
		"blog":"https://github.blog",
		"email":"octocat@github.com"
	}`)

	saveResponse := httptest.NewRecorder()
	handler.ServeHTTP(saveResponse, httptest.NewRequest(http.MethodPost, "/api/users", bytes.NewReader(body)))
	if saveResponse.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d; body = %s", saveResponse.Code, http.StatusCreated, saveResponse.Body.String())
	}

	var saved userProfile
	if err := json.NewDecoder(saveResponse.Body).Decode(&saved); err != nil {
		t.Fatalf("decode saved user: %v", err)
	}
	if saved.ID == "" || saved.GitHubUsername != "octocat" || saved.Bio != "GitHub mascot" {
		t.Fatalf("unexpected saved user: %+v", saved)
	}

	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want %d", listResponse.Code, http.StatusOK)
	}

	var result struct {
		Users []userProfile `json:"users"`
	}
	if err := json.NewDecoder(listResponse.Body).Decode(&result); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(result.Users) != 1 || result.Users[0] != saved {
		t.Fatalf("users = %+v, want saved user %+v", result.Users, saved)
	}
}

func TestSaveKeepsDuplicateGitHubUserQueries(t *testing.T) {
	handler := newTestAPI(t)

	firstResponse := httptest.NewRecorder()
	handler.ServeHTTP(firstResponse, httptest.NewRequest(http.MethodPost, "/api/users", bytes.NewBufferString(`{"github_username":"octocat","bio":"old"}`)))
	if firstResponse.Code != http.StatusCreated {
		t.Fatalf("first POST status = %d", firstResponse.Code)
	}

	secondResponse := httptest.NewRecorder()
	handler.ServeHTTP(secondResponse, httptest.NewRequest(http.MethodPost, "/api/users", bytes.NewBufferString(`{"github_username":"Octocat","bio":"new"}`)))
	if secondResponse.Code != http.StatusCreated {
		t.Fatalf("second POST status = %d, want %d", secondResponse.Code, http.StatusCreated)
	}

	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	var result struct {
		Users []userProfile `json:"users"`
	}
	if err := json.NewDecoder(listResponse.Body).Decode(&result); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	if len(result.Users) != 2 {
		t.Fatalf("users = %+v, want two independent records", result.Users)
	}
}

func TestSaveRejectsInvalidUser(t *testing.T) {
	handler := newTestAPI(t)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/users", bytes.NewBufferString(`{"github_username":"-invalid-"}`)))

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestCORSPreflight(t *testing.T) {
	handler := newTestAPI(t)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodOptions, "/api/users", nil))

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
	if origin := response.Header().Get("Access-Control-Allow-Origin"); origin != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want %q", origin, "*")
	}
}

func TestUpdateAndDeleteUser(t *testing.T) {
	handler := newTestAPI(t)
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, httptest.NewRequest(http.MethodPost, "/api/users", bytes.NewBufferString(`{"github_username":"octocat","name":"Old"}`)))
	var user userProfile
	if err := json.NewDecoder(created.Body).Decode(&user); err != nil {
		t.Fatal(err)
	}

	updated := httptest.NewRecorder()
	handler.ServeHTTP(updated, httptest.NewRequest(http.MethodPut, "/api/users/"+user.ID, bytes.NewBufferString(`{"github_username":"octocat","name":"New"}`)))
	if updated.Code != http.StatusOK {
		t.Fatalf("PUT status = %d; body = %s", updated.Code, updated.Body.String())
	}
	var updatedUser userProfile
	_ = json.NewDecoder(updated.Body).Decode(&updatedUser)
	if updatedUser.Name != "New" {
		t.Fatalf("updated name = %q", updatedUser.Name)
	}

	deleted := httptest.NewRecorder()
	handler.ServeHTTP(deleted, httptest.NewRequest(http.MethodDelete, "/api/users/"+user.ID, nil))
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d", deleted.Code)
	}

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodDelete, "/api/users/"+user.ID, nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("second DELETE status = %d", missing.Code)
	}
}

func TestDatabaseConfigFromEnvUsesDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://local/example")
	t.Setenv("DB_HOST", "ignored.rds.amazonaws.com")

	config := databaseConfigFromEnv()
	if config.URL != "postgres://local/example" || config.Host != "" {
		t.Fatalf("config = %+v, want explicit DATABASE_URL", config)
	}
}

func TestDatabaseConfigFromEnvUsesRDSIAM(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DB_HOST", "example.cluster-abc.ap-southeast-1.rds.amazonaws.com")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "personal_page")
	t.Setenv("DB_USER", "personal_page_app")
	t.Setenv("AWS_REGION", "ap-southeast-1")
	t.Setenv("DB_SSL_ROOT_CERT", "/tmp/rds-ca.pem")

	config := databaseConfigFromEnv()
	if config.URL != "" || config.Host != "example.cluster-abc.ap-southeast-1.rds.amazonaws.com" ||
		config.Port != "5432" || config.Name != "personal_page" || config.User != "personal_page_app" ||
		config.Region != "ap-southeast-1" || config.SSLRootCert != "/tmp/rds-ca.pem" {
		t.Fatalf("unexpected IAM database config: %+v", config)
	}
}
