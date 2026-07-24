package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

const maxQueryAttempts = 3

const (
	queryLaneBlue  = "blue"
	queryLaneGreen = "green"
)

var (
	queryProcessingDelay       = 5 * time.Second
	shouldSimulateQueryFailure = randomHalf
)

type queryMessage struct {
	TaskID   string `json:"task_id"`
	Username string `json:"username"`
}

type queryPublisher interface {
	publish(context.Context, queryMessage) error
}

type queryWorker interface {
	run(context.Context)
}

type snsPublishAPI interface {
	Publish(context.Context, *sns.PublishInput, ...func(*sns.Options)) (*sns.PublishOutput, error)
}

type snsQueryPublisher struct {
	client   snsPublishAPI
	topicARN string
	lane     string
}

func (p *snsQueryPublisher) publish(ctx context.Context, message queryMessage) error {
	body, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode query message: %w", err)
	}
	_, err = p.client.Publish(ctx, &sns.PublishInput{
		TopicArn: aws.String(p.topicARN),
		Message:  aws.String(string(body)),
		MessageAttributes: map[string]snstypes.MessageAttributeValue{
			"worker_lane": {
				DataType:    aws.String("String"),
				StringValue: aws.String(p.lane),
			},
		},
	})
	if err != nil {
		return fmt.Errorf("publish query message to SNS: %w", err)
	}
	return nil
}

type sqsQueryWorker struct {
	client   *sqs.Client
	queueURL string
	store    userStore
	github   githubLookup
}

func (w *sqsQueryWorker) run(ctx context.Context) {
	for ctx.Err() == nil {
		output, err := w.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(w.queueURL),
			MaxNumberOfMessages: 10,
			WaitTimeSeconds:     20,
			VisibilityTimeout:   60,
			MessageSystemAttributeNames: []sqstypes.MessageSystemAttributeName{
				sqstypes.MessageSystemAttributeNameApproximateReceiveCount,
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Error("SQS 拉取查询任务失败", "error", err)
			time.Sleep(time.Second)
			continue
		}
		for _, message := range output.Messages {
			var query queryMessage
			if err := json.Unmarshal([]byte(aws.ToString(message.Body)), &query); err != nil || query.TaskID == "" || query.Username == "" {
				slog.Error("收到无效的查询任务", "message_id", aws.ToString(message.MessageId), "error", err)
				w.delete(ctx, aws.ToString(message.ReceiptHandle))
				continue
			}
			attempt, _ := strconv.Atoi(message.Attributes[string(sqstypes.MessageSystemAttributeNameApproximateReceiveCount)])
			if attempt == 0 {
				attempt = 1
			}
			if err := processQuery(ctx, w.store, w.github, query, attempt >= maxQueryAttempts); err != nil {
				slog.Error("处理 GitHub 查询任务失败", "task_id", query.TaskID, "attempt", attempt, "error", err)
				continue
			}
			w.delete(ctx, aws.ToString(message.ReceiptHandle))
		}
	}
}

func (w *sqsQueryWorker) delete(ctx context.Context, receiptHandle string) {
	if _, err := w.client.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: aws.String(w.queueURL), ReceiptHandle: aws.String(receiptHandle)}); err != nil {
		slog.Error("删除已处理的 SQS 消息失败", "error", err)
	}
}

type localQueryQueue struct {
	messages chan queryMessage
	store    userStore
	github   githubLookup
}

func (q *localQueryQueue) publish(ctx context.Context, message queryMessage) error {
	select {
	case q.messages <- message:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *localQueryQueue) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case message := <-q.messages:
			if err := processQuery(ctx, q.store, q.github, message, true); err != nil {
				slog.Error("本地异步查询任务失败", "task_id", message.TaskID, "error", err)
			}
		}
	}
}

func processQuery(ctx context.Context, store userStore, github githubLookup, message queryMessage, finalAttempt bool) error {
	started, err := store.startQuery(ctx, message.TaskID)
	if err != nil {
		return fmt.Errorf("mark query processing: %w", err)
	}
	if !started {
		return nil
	}
	if err := waitForSimulatedProcessing(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		if markErr := store.failQuery(ctx, message.TaskID, "模拟任务失败（50% 概率）", finalAttempt); markErr != nil {
			return fmt.Errorf("simulation failed (%v) and status update failed: %w", err, markErr)
		}
		return err
	}

	user, err := github.lookup(ctx, message.Username)
	if err != nil {
		failure := queryFailureMessage(err)
		if markErr := store.failQuery(ctx, message.TaskID, failure, finalAttempt); markErr != nil {
			return fmt.Errorf("lookup failed (%v) and status update failed: %w", err, markErr)
		}
		return err
	}

	request := user.saveRequest()
	request.trimFields()
	if validation := request.validate(); validation != "" {
		err = fmt.Errorf("invalid GitHub profile: %s", validation)
		if markErr := store.failQuery(ctx, message.TaskID, "GitHub 返回了无效的账户信息", finalAttempt); markErr != nil {
			return fmt.Errorf("%v; status update failed: %w", err, markErr)
		}
		return err
	}
	if err := store.completeQuery(ctx, message.TaskID, request); err != nil {
		if markErr := store.failQuery(ctx, message.TaskID, "保存查询结果失败", finalAttempt); markErr != nil {
			return fmt.Errorf("save GitHub profile failed (%v) and status update failed: %w", err, markErr)
		}
		return fmt.Errorf("save GitHub profile: %w", err)
	}
	return nil
}

func waitForSimulatedProcessing(ctx context.Context) error {
	timer := time.NewTimer(queryProcessingDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	if shouldSimulateQueryFailure() {
		return errors.New("simulated query failure")
	}
	return nil
}

func randomHalf() bool {
	var value [1]byte
	if _, err := rand.Read(value[:]); err != nil {
		slog.Error("生成模拟失败概率随机数失败", "error", err)
		return false
	}
	return value[0]&1 == 1
}

func queryFailureMessage(err error) string {
	var apiError *githubAPIError
	if errors.As(err, &apiError) {
		switch apiError.StatusCode {
		case http.StatusNotFound:
			return "未找到该 GitHub 用户"
		case http.StatusUnauthorized:
			return "GitHub Access Token 无效或已过期"
		case http.StatusForbidden:
			return "GitHub API 请求受限"
		default:
			return fmt.Sprintf("GitHub 查询失败（%d）", apiError.StatusCode)
		}
	}
	return "GitHub 服务暂时不可用"
}

func newQueryQueue(ctx context.Context, store userStore, github githubLookup) (queryPublisher, queryWorker, error) {
	topicARN := strings.TrimSpace(os.Getenv("QUERY_TOPIC_ARN"))
	queueURL := strings.TrimSpace(os.Getenv("QUERY_QUEUE_URL"))
	if topicARN == "" && queueURL == "" {
		queue := &localQueryQueue{messages: make(chan queryMessage, 100), store: store, github: github}
		slog.Info("未配置 AWS 查询队列，使用本地内存异步队列")
		return queue, queue, nil
	}
	if topicARN == "" || queueURL == "" {
		return nil, nil, fmt.Errorf("QUERY_TOPIC_ARN and QUERY_QUEUE_URL must be configured together")
	}
	lane := strings.ToLower(strings.TrimSpace(os.Getenv("QUERY_LANE")))
	if lane != queryLaneBlue && lane != queryLaneGreen {
		return nil, nil, fmt.Errorf("QUERY_LANE must be blue or green when the AWS query queue is configured")
	}
	region := envOrDefault("AWS_REGION", os.Getenv("AWS_DEFAULT_REGION"))
	config, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		return nil, nil, fmt.Errorf("load AWS config for query queue: %w", err)
	}
	slog.Info("已配置 AWS 异步查询通道", "lane", lane)
	return &snsQueryPublisher{client: sns.NewFromConfig(config), topicARN: topicARN, lane: lane}, &sqsQueryWorker{
		client: sqs.NewFromConfig(config), queueURL: queueURL, store: store, github: github,
	}, nil
}
