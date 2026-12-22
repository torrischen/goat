package dynamodb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/torrischen/goat/agent/contextmgr"
	"github.com/torrischen/goat/agent/message"
)

// Exercise the real SDK paginator, request encoding and error decoding without AWS.
type mockHTTP func(*http.Request) (*http.Response, error)

func (f mockHTTP) Do(req *http.Request) (*http.Response, error) { return f(req) }

type wireItem map[string]map[string]any

type wireRequest struct {
	ConsistentRead            bool
	ExclusiveStartKey         wireItem
	ExpressionAttributeValues wireItem
	ConditionExpression       string
	Item                      wireItem
	RequestItems              map[string][]map[string]struct{ Item, Key wireItem }
	TransactItems             []map[string]struct{ Item wireItem }
}

func mockStore(t *testing.T, handle func(string, wireRequest) any) *DynamoDBStore {
	t.Helper()
	client := dynamodb.NewFromConfig(aws.Config{
		Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, RetryMaxAttempts: 1,
		HTTPClient: mockHTTP(func(req *http.Request) (*http.Response, error) {
			var input wireRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			_, op, _ := strings.Cut(req.Header.Get("X-Amz-Target"), ".")
			out := handle(op, input)
			status := 200
			if code, ok := out.(string); ok {
				status = 400
				out = map[string]string{"__type": code, "message": code}
			}
			data, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
		}),
	})
	return NewDynamoDBStoreWithClient(client, "test")
}

func TestManagerLoadPinsGenerationAcrossPages(t *testing.T) {
	for _, generation := range []string{"legacy", "v2:published"} {
		t.Run(generation, func(t *testing.T) {
			gets, queries := 0, 0
			store := mockStore(t, func(op string, req wireRequest) any {
				if !req.ConsistentRead {
					t.Fatalf("%s is eventually consistent", op)
				}
				if op == "GetItem" {
					gets++
					return map[string]any{"Item": wireItem{"uid": {"S": "ctx"}, "generation": {"S": generation}, "committed_seq": {"N": "2"}}}
				}
				if op != "Query" || queries >= 2 {
					t.Fatalf("unexpected %s", op)
				}
				queries++
				prefix := ""
				if generation != "legacy" {
					prefix = "GEN#v2:published#"
				}
				if req.ExpressionAttributeValues[":from_sk"]["S"] != prefix+messageSK(1) || req.ExpressionAttributeValues[":to_sk"]["S"] != prefix+messageSK(2) {
					t.Fatalf("wrong range: %v", req.ExpressionAttributeValues)
				}
				if queries == 2 && req.ExclusiveStartKey["sk"]["S"] != prefix+messageSK(1) {
					t.Fatal("missing continuation key")
				}
				msg, _ := json.Marshal(message.UserMessage(fmt.Sprint(queries)))
				page := map[string]any{"Items": []any{map[string]any{"seq": map[string]string{"N": fmt.Sprint(queries)}, "message": map[string][]byte{"B": msg}}}}
				if queries == 1 {
					page["LastEvaluatedKey"] = wireItem{"pk": {"S": "CTX#ctx#committed"}, "sk": {"S": prefix + messageSK(1)}}
				}
				return page
			})
			msgs, err := contextmgr.NewManager(store).Load(t.Context(), "ctx")
			if err != nil || gets != 1 || len(msgs) != 2 || msgs[0].Text() != "1" || msgs[1].Text() != "2" {
				t.Fatalf("Load: %v, gets=%d, messages=%v", err, gets, msgs)
			}
		})
	}
}

func TestRetiredRangeCleanupIsScopedAndPaginated(t *testing.T) {
	const prefix = "GEN#v2:retired#MSG#"
	queries, deletes := 0, 0
	store := mockStore(t, func(op string, req wireRequest) any {
		switch op {
		case "Query":
			queries++
			if queries > 2 || req.ExpressionAttributeValues[":prefix"]["S"] != prefix || (queries == 2 && req.ExclusiveStartKey == nil) {
				t.Fatalf("unexpected cleanup query: %+v", req)
			}
			key := wireItem{"pk": {"S": "CTX#ctx#committed"}, "sk": {"S": prefix + padSeq(uint64(queries))}}
			out := map[string]any{"Items": []wireItem{key}}
			if queries == 1 {
				out["LastEvaluatedKey"] = key
			}
			return out
		case "BatchWriteItem":
			for _, write := range req.RequestItems["test"] {
				deletes++
				if write["DeleteRequest"].Key["sk"]["S"] != prefix+padSeq(uint64(deletes)) {
					t.Fatalf("unexpected deletion: %v", write)
				}
			}
		default:
			t.Fatalf("unexpected %s", op)
		}
		return struct{}{}
	})
	if err := store.deleteRange(t.Context(), "CTX#ctx#committed", prefix); err != nil || deletes != 2 {
		t.Fatalf("cleanup deleted %d rows: %v", deletes, err)
	}
}

func TestReplacePublication(t *testing.T) {
	for _, mode := range []string{"success", "batch failure", "conflict"} {
		t.Run(mode, func(t *testing.T) {
			var generation string
			batches, publications := 0, 0
			store := mockStore(t, func(op string, req wireRequest) any {
				switch op {
				case "BatchWriteItem":
					batches++
					batch := req.RequestItems["test"]
					if batches > 3 || len(batch) != []int{25, 1, 1}[batches-1] {
						t.Fatalf("unexpected batch %d, size %d", batches, len(batch))
					}
					for i, write := range batch {
						item := write["PutRequest"].Item
						sk, _ := item["sk"]["S"].(string)
						if generation == "" {
							generation = strings.TrimSuffix(strings.TrimPrefix(sk, "GEN#"), "#"+messageSK(1))
						}
						seq := []int{i + 1, 25, 26}[batches-1]
						if !strings.HasPrefix(generation, "v2:") || sk != "GEN#"+generation+"#"+messageSK(uint64(seq)) {
							t.Fatalf("write outside private generation or incorrect retry: %v", write)
						}
					}
					if batches == 1 {
						return map[string]any{"UnprocessedItems": map[string]any{"test": []any{map[string]any{"PutRequest": map[string]any{"Item": batch[24]["PutRequest"].Item}}}}}
					}
					if mode == "batch failure" && batches == 3 {
						return "ValidationException"
					}
				case "PutItem":
					publications++
					if batches != 3 || req.Item["generation"]["S"] != generation || req.Item["pending_start"]["N"] != "1" || req.ConditionExpression == "" || req.ExpressionAttributeValues[":v"]["N"] != "4" || req.ExpressionAttributeValues[":g"]["S"] != "legacy" {
						t.Fatalf("invalid publication: %+v", req)
					}
					if mode == "conflict" {
						return "ConditionalCheckFailedException"
					}
				case "GetItem":
					return map[string]any{"Item": wireItem{"generation": {"S": "legacy"}, "version": {"N": "5"}}}
				case "TransactWriteItems":
					if req.TransactItems[1]["Put"].Item["sk"]["S"] != "GEN#"+generation+"#"+messageSK(27) || req.TransactItems[2]["Put"].Item["sk"]["S"] != messageSK(2) {
						t.Fatal("append did not preserve committed/pending key layout")
					}
				default:
					t.Fatalf("unexpected %s", op)
				}
				return struct{}{}
			})
			rows := make([]contextmgr.MessageRow, 26)
			for i := range rows {
				rows[i] = contextmgr.MessageRow{UID: "ctx", Lane: contextmgr.LaneCommitted, Seq: uint64(i + 1), Message: message.UserMessage("new")}
			}
			next := &contextmgr.Head{UID: "ctx", Generation: "legacy", Version: 5, CommittedSeq: 26, PendingStart: 1, PendingSeq: 1}
			err := store.ReplaceCommitted(t.Context(), "ctx", rows, next, 4)
			switch mode {
			case "batch failure":
				if err == nil || publications != 0 || batches != 3 {
					t.Fatalf("incomplete stage published: %d, err=%v", publications, err)
				}
			case "conflict":
				if !errors.Is(err, contextmgr.ErrCASConflict) {
					t.Fatalf("CAS conflict: %v", err)
				}
			case "success":
				if err != nil || publications != 1 {
					t.Fatalf("publication: %d, err=%v", publications, err)
				}
				next.Generation, next.Version, next.CommittedSeq, next.PendingSeq = generation, 6, 27, 2
				rows[0].Seq, rows[1].Seq, rows[1].Lane = 27, 2, contextmgr.LanePending
				if err := store.CommitAppend(t.Context(), rows[:2], next, 5); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
