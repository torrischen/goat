package dynamodb

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/contextmgr"
	"github.com/torrischen/goat/util/logging"
)

const generationPrefix = "v2:"

func newGeneration() string { return generationPrefix + uuid.NewString() }

// Legacy heads have unprefixed UUIDs and address MSG#... directly. Pending
// messages do not move when committed history is replaced.
func generationPrefixSK(generation string, lane contextmgr.Lane) string {
	if lane == contextmgr.LaneCommitted && strings.HasPrefix(generation, generationPrefix) {
		return "GEN#" + generation + "#"
	}
	return ""
}

func generationSK(generation string, lane contextmgr.Lane, seq uint64) string {
	return generationPrefixSK(generation, lane) + messageSK(seq)
}

func versionValues(version uint64, generation string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		":v": &types.AttributeValueMemberN{Value: strconv.FormatUint(version, 10)},
		":g": &types.AttributeValueMemberS{Value: generation},
	}
}

func (s *DynamoDBStore) stageRows(ctx context.Context, uid common.ContextUID, generation string, rows []contextmgr.MessageRow) error {
	var seq uint64
	for batch := range slices.Chunk(rows, 25) {
		requests := make([]types.WriteRequest, 0, len(batch))
		for _, row := range batch {
			seq++
			if row.UID != uid || row.Lane != contextmgr.LaneCommitted || row.Seq != seq || row.Message == nil {
				return fmt.Errorf("invalid replacement row at seq %d", seq)
			}
			item, err := messageRowToItem(row)
			if err != nil {
				return err
			}
			item.SK = generationSK(generation, row.Lane, row.Seq)
			attrs, err := attributevalue.MarshalMap(item)
			if err != nil {
				return fmt.Errorf("marshal replacement row: %w", err)
			}
			requests = append(requests, types.WriteRequest{PutRequest: &types.PutRequest{Item: attrs}})
		}
		if err := s.writeBatch(ctx, requests); err != nil {
			return fmt.Errorf("stage replacement: %w", err)
		}
	}
	return nil
}

// BatchWriteItem may succeed while returning a subset of the requests for retry.
func (s *DynamoDBStore) writeBatch(ctx context.Context, requests []types.WriteRequest) error {
	for attempt := 0; ; attempt++ {
		out, err := s.client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{s.tableName: requests},
		})
		if err != nil {
			return err
		}
		requests = out.UnprocessedItems[s.tableName]
		if len(requests) == 0 {
			return nil
		}
		if attempt >= 6 {
			return fmt.Errorf("%d unprocessed DynamoDB writes after retries", len(requests))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After((10 * time.Millisecond) << attempt):
		}
	}
}

// Retired generations are never reused. Give in-flight readers a grace period;
// DeleteContext also sweeps any orphaned rows left by a process exit.
func (s *DynamoDBStore) retire(uid common.ContextUID, generation string) {
	prefix := generationPrefixSK(generation, contextmgr.LaneCommitted) + "MSG#"
	time.AfterFunc(5*time.Minute, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.deleteRange(ctx, messagePK(uid, contextmgr.LaneCommitted), prefix); err != nil {
			logging.Errorf("DynamoDB: cleanup of retired generation for %s failed: %v", uid, err)
		}
	})
}

func (s *DynamoDBStore) deleteRange(ctx context.Context, pk, prefix string) error {
	input := &dynamodb.QueryInput{
		TableName:              aws.String(s.tableName),
		ConsistentRead:         aws.Bool(true),
		KeyConditionExpression: aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": &types.AttributeValueMemberS{Value: pk},
		},
		ProjectionExpression: aws.String("pk, sk"),
	}
	if prefix != "" {
		input.KeyConditionExpression = aws.String("pk = :pk AND begins_with(sk, :prefix)")
		input.ExpressionAttributeValues[":prefix"] = &types.AttributeValueMemberS{Value: prefix}
	}
	pages := dynamodb.NewQueryPaginator(s.client, input)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("query messages for deletion: %w", err)
		}
		for batch := range slices.Chunk(page.Items, 25) {
			requests := make([]types.WriteRequest, 0, len(batch))
			for _, key := range batch {
				requests = append(requests, types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: key}})
			}
			if err := s.writeBatch(ctx, requests); err != nil {
				return fmt.Errorf("delete messages: %w", err)
			}
		}
	}
	return nil
}
