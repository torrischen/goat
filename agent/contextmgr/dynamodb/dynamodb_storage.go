package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/bytedance/sonic"
	"github.com/torrischen/goat/agent/common"
	"github.com/torrischen/goat/agent/contextmgr"
	"github.com/torrischen/goat/agent/message"
)

const (
	defaultTableName = "goat_contexts"
	defaultRegion    = "us-east-1"
)

// Config configures the DynamoDB context store.
type Config struct {
	TableName string
	Region    string

	// Optional: provide AWS config directly
	AWSConfig *aws.Config

	// Optional: AWS credentials (if AWSConfig is nil)
	AWSAccessKeyID     string
	AWSSecretAccessKey string
	AWSSessionToken    string

	// AutoCreateTable creates the table if it doesn't exist (default: true)
	// Use nil for default behavior (auto-create), false to disable, true to enable explicitly
	AutoCreateTable bool

	// ReadCapacityUnits for provisioned mode (0 = on-demand)
	ReadCapacityUnits int64
	// WriteCapacityUnits for provisioned mode (0 = on-demand)
	WriteCapacityUnits int64
}

// DynamoDBStore persists context heads and messages in a single DynamoDB table.
type DynamoDBStore struct {
	client    *dynamodb.Client
	tableName string
}

var _ contextmgr.Store = (*DynamoDBStore)(nil)

// NewDynamoDBStore creates a new DynamoDB store with automatic table creation.
func NewDynamoDBStore(ctx context.Context, cfg Config) (*DynamoDBStore, error) {
	tableName := cfg.TableName
	if tableName == "" {
		tableName = defaultTableName
	}

	// Load AWS config
	awsConfig := cfg.AWSConfig
	if awsConfig == nil {
		region := cfg.Region
		if region == "" {
			region = defaultRegion
		}

		configOpts := []func(*config.LoadOptions) error{
			config.WithRegion(region),
		}

		// If explicit credentials are provided, use them
		if cfg.AWSAccessKeyID != "" && cfg.AWSSecretAccessKey != "" {
			configOpts = append(configOpts, config.WithCredentialsProvider(
				aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
					return aws.Credentials{
						AccessKeyID:     cfg.AWSAccessKeyID,
						SecretAccessKey: cfg.AWSSecretAccessKey,
						SessionToken:    cfg.AWSSessionToken,
						Source:          "StaticCredentials",
					}, nil
				}),
			))
		}

		loadedConfig, err := config.LoadDefaultConfig(ctx, configOpts...)
		if err != nil {
			return nil, fmt.Errorf("load AWS config: %w", err)
		}
		awsConfig = &loadedConfig
	}

	client := dynamodb.NewFromConfig(*awsConfig)

	store := &DynamoDBStore{
		client:    client,
		tableName: tableName,
	}

	if cfg.AutoCreateTable {
		if err := store.ensureTable(ctx, cfg); err != nil {
			return nil, fmt.Errorf("ensure DynamoDB table: %w", err)
		}
	}

	return store, nil
}

// NewDynamoDBStoreWithClient wraps an existing DynamoDB client.
func NewDynamoDBStoreWithClient(client *dynamodb.Client, tableName string) *DynamoDBStore {
	if tableName == "" {
		tableName = defaultTableName
	}
	return &DynamoDBStore{
		client:    client,
		tableName: tableName,
	}
}

// ensureTable creates the table if it doesn't exist.
func (s *DynamoDBStore) ensureTable(ctx context.Context, cfg Config) error {
	// Check if table exists
	_, err := s.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{
		TableName: aws.String(s.tableName),
	})

	if err == nil {
		// Table exists
		return nil
	}

	// Check if it's a "table not found" error
	var notFoundErr *types.ResourceNotFoundException
	if !errors.As(err, &notFoundErr) {
		return fmt.Errorf("describe table: %w", err)
	}

	// Table doesn't exist, create it
	billingMode := types.BillingModePayPerRequest
	var provisionedThroughput *types.ProvisionedThroughput

	if cfg.ReadCapacityUnits > 0 || cfg.WriteCapacityUnits > 0 {
		billingMode = types.BillingModeProvisioned
		provisionedThroughput = &types.ProvisionedThroughput{
			ReadCapacityUnits:  aws.Int64(cfg.ReadCapacityUnits),
			WriteCapacityUnits: aws.Int64(cfg.WriteCapacityUnits),
		}
	}

	createInput := &dynamodb.CreateTableInput{
		TableName:                 aws.String(s.tableName),
		BillingMode:               billingMode,
		DeletionProtectionEnabled: aws.Bool(true),
		AttributeDefinitions: []types.AttributeDefinition{
			{
				AttributeName: aws.String("pk"),
				AttributeType: types.ScalarAttributeTypeS,
			},
			{
				AttributeName: aws.String("sk"),
				AttributeType: types.ScalarAttributeTypeS,
			},
		},
		KeySchema: []types.KeySchemaElement{
			{
				AttributeName: aws.String("pk"),
				KeyType:       types.KeyTypeHash,
			},
			{
				AttributeName: aws.String("sk"),
				KeyType:       types.KeyTypeRange,
			},
		},
		ProvisionedThroughput: provisionedThroughput,
	}

	_, err = s.client.CreateTable(ctx, createInput)
	if err != nil {
		return fmt.Errorf("create table: %w", err)
	}

	// Wait for table to be active (timeout: 5 minutes)
	waiter := dynamodb.NewTableExistsWaiter(s.client)
	err = waiter.Wait(ctx, &dynamodb.DescribeTableInput{
		TableName: aws.String(s.tableName),
	}, 5*time.Minute)
	if err != nil {
		return fmt.Errorf("wait for table: %w", err)
	}

	return nil
}

// NewDynamoDBContextManager creates a Manager backed by DynamoDB.
func NewDynamoDBContextManager(ctx context.Context, config Config) (*contextmgr.Manager, error) {
	store, err := NewDynamoDBStore(ctx, config)
	if err != nil {
		return nil, err
	}
	return contextmgr.NewManager(store), nil
}

func (s *DynamoDBStore) LoadHead(ctx context.Context, uid common.ContextUID) (*contextmgr.Head, error) {
	result, err := s.client.GetItem(ctx, &dynamodb.GetItemInput{
		ConsistentRead: aws.Bool(true),
		TableName:      aws.String(s.tableName),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: headPK(uid)},
			"sk": &types.AttributeValueMemberS{Value: "META"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("get head: %w", err)
	}

	if result.Item == nil {
		return nil, contextmgr.ErrContextNotFound
	}

	var item HeadItem
	if err := attributevalue.UnmarshalMap(result.Item, &item); err != nil {
		return nil, fmt.Errorf("unmarshal head: %w", err)
	}

	return headItemToHead(&item), nil
}

func (s *DynamoDBStore) CommitAppend(ctx context.Context, rows []contextmgr.MessageRow, next *contextmgr.Head, expectVersion uint64) error {
	if next == nil {
		return errors.New("commit append requires a head")
	}

	// Build transaction items
	transactItems := []types.TransactWriteItem{}

	// 1. Put or update head with version check
	headItem := headToHeadItem(next)
	if expectVersion == 0 {
		// Never reuse a legacy committed range that may still be awaiting cleanup.
		headItem.Generation = newGeneration()
	}
	headAttrs, err := attributevalue.MarshalMap(headItem)
	if err != nil {
		return fmt.Errorf("marshal head: %w", err)
	}

	if expectVersion == 0 {
		// Create new context - use condition to prevent overwrite
		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName:           aws.String(s.tableName),
				Item:                headAttrs,
				ConditionExpression: aws.String("attribute_not_exists(pk)"),
			},
		})
	} else {
		// Update existing context with version check
		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName:                 aws.String(s.tableName),
				Item:                      headAttrs,
				ConditionExpression:       aws.String("#v = :v AND generation = :g"),
				ExpressionAttributeNames:  map[string]string{"#v": "version"},
				ExpressionAttributeValues: versionValues(expectVersion, next.Generation),
			},
		})
	}

	// 2. Put all message rows
	for _, row := range rows {
		msgItem, err := messageRowToItem(row)
		if err != nil {
			return err
		}

		msgItem.SK = generationSK(headItem.Generation, row.Lane, row.Seq)
		msgAttrs, err := attributevalue.MarshalMap(msgItem)
		if err != nil {
			return fmt.Errorf("marshal message: %w", err)
		}

		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName: aws.String(s.tableName),
				Item:      msgAttrs,
			},
		})
	}

	// Execute transaction
	_, err = s.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})

	if err != nil {
		// Check for condition check failure
		var txCanceledErr *types.TransactionCanceledException
		if errors.As(err, &txCanceledErr) {
			if len(txCanceledErr.CancellationReasons) > 0 {
				reason := txCanceledErr.CancellationReasons[0]
				if reason.Code != nil && *reason.Code == "ConditionalCheckFailed" {
					if expectVersion == 0 {
						return contextmgr.ErrCASConflict // Context already exists
					}
					// Check if context exists
					_, loadErr := s.LoadHead(ctx, next.UID)
					if loadErr != nil {
						if errors.Is(loadErr, contextmgr.ErrContextNotFound) {
							return contextmgr.ErrContextNotFound
						}
						return loadErr
					}
					return contextmgr.ErrCASConflict
				}
			}
		}
		return fmt.Errorf("transaction failed: %w", err)
	}

	return nil
}

func (s *DynamoDBStore) ReadMessages(ctx context.Context, uid common.ContextUID, lane contextmgr.Lane, fromSeq, toSeq uint64) ([]contextmgr.MessageRow, error) {
	if fromSeq == 0 || toSeq < fromSeq {
		return []contextmgr.MessageRow{}, nil
	}

	if lane == contextmgr.LanePending {
		return s.readRange(ctx, uid, lane, "", fromSeq, toSeq)
	}
	head, err := s.LoadHead(ctx, uid)
	if errors.Is(err, contextmgr.ErrContextNotFound) {
		return []contextmgr.MessageRow{}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.ReadMessagesAtHead(ctx, head, lane, fromSeq, min(toSeq, head.CommittedSeq))
}

// ReadMessagesAtHead pins every page to the generation that supplied the watermark.
func (s *DynamoDBStore) ReadMessagesAtHead(ctx context.Context, head *contextmgr.Head, lane contextmgr.Lane, fromSeq, toSeq uint64) ([]contextmgr.MessageRow, error) {
	rows, err := s.readRange(ctx, head.UID, lane, head.Generation, fromSeq, toSeq)
	if err != nil || fromSeq == 0 || fromSeq > toSeq {
		return rows, err
	}
	// A reader outliving the retirement grace period must never see a partial log.
	if uint64(len(rows)) != toSeq-fromSeq+1 {
		return nil, fmt.Errorf("%w: incomplete %s snapshot", contextmgr.ErrRevisionConflict, lane)
	}
	return rows, nil
}

func (s *DynamoDBStore) readRange(ctx context.Context, uid common.ContextUID, lane contextmgr.Lane, generation string, fromSeq, toSeq uint64) ([]contextmgr.MessageRow, error) {
	if fromSeq == 0 || toSeq < fromSeq {
		return []contextmgr.MessageRow{}, nil
	}
	pages := dynamodb.NewQueryPaginator(s.client, &dynamodb.QueryInput{
		ConsistentRead:         aws.Bool(true),
		TableName:              aws.String(s.tableName),
		KeyConditionExpression: aws.String("pk = :pk AND sk BETWEEN :from_sk AND :to_sk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":      &types.AttributeValueMemberS{Value: messagePK(uid, lane)},
			":from_sk": &types.AttributeValueMemberS{Value: generationSK(generation, lane, fromSeq)},
			":to_sk":   &types.AttributeValueMemberS{Value: generationSK(generation, lane, toSeq)},
		},
	})
	rows := []contextmgr.MessageRow{}
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("query messages: %w", err)
		}
		for _, item := range page.Items {
			var msgItem MessageItem
			if err := attributevalue.UnmarshalMap(item, &msgItem); err != nil {
				return nil, fmt.Errorf("unmarshal message: %w", err)
			}
			row, err := itemToMessageRow(&msgItem)
			if err != nil {
				return nil, err
			}
			rows = append(rows, *row)
		}
	}
	return rows, nil
}

func (s *DynamoDBStore) ReplaceCommitted(ctx context.Context, uid common.ContextUID, rows []contextmgr.MessageRow, next *contextmgr.Head, expectVersion uint64) error {
	if next == nil || next.UID != uid {
		return errors.New("replacement head UID does not match context UID")
	}

	if uint64(len(rows)) != next.CommittedSeq {
		return errors.New("replacement row count does not match committed watermark")
	}
	// Stage in a private sort-key range. The old head and pending lane remain
	// untouched until every batch (including any unprocessed items) succeeds.
	generation := newGeneration()
	if err := s.stageRows(ctx, uid, generation, rows); err != nil {
		s.retire(uid, generation)
		return err
	}
	headItem := headToHeadItem(next)
	headItem.Generation = generation
	headAttrs, err := attributevalue.MarshalMap(headItem)
	if err != nil {
		s.retire(uid, generation)
		return fmt.Errorf("marshal head: %w", err)
	}
	_, err = s.client.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:                 aws.String(s.tableName),
		Item:                      headAttrs,
		ConditionExpression:       aws.String("#v = :v AND generation = :g"),
		ExpressionAttributeNames:  map[string]string{"#v": "version"},
		ExpressionAttributeValues: versionValues(expectVersion, next.Generation),
	})
	if err == nil {
		s.retire(uid, next.Generation)
		return nil
	}
	// A timeout or an SDK retry can mask a successful publication. Never
	// remove the staging range on an ambiguous failure.
	var conflict *types.ConditionalCheckFailedException
	if !errors.As(err, &conflict) {
		return fmt.Errorf("publish replacement: %w", err)
	}
	current, err := s.LoadHead(ctx, uid)
	if err != nil {
		return err
	}
	if current.Generation == generation {
		s.retire(uid, next.Generation)
		return nil
	}
	s.retire(uid, generation)
	return contextmgr.ErrCASConflict
}

func (s *DynamoDBStore) DeleteContext(ctx context.Context, uid common.ContextUID) error {
	// Query all items for this context
	// We need to delete both HEAD and all messages

	// 1. Delete head
	headPk := headPK(uid)
	_, err := s.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(s.tableName),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: headPk},
			"sk": &types.AttributeValueMemberS{Value: "META"},
		},
	})
	if err != nil {
		return fmt.Errorf("delete head: %w", err)
	}

	// 2. Delete all messages (both committed and pending lanes)
	for _, lane := range []contextmgr.Lane{contextmgr.LaneCommitted, contextmgr.LanePending} {
		if err := s.deleteRange(ctx, messagePK(uid, lane), ""); err != nil {
			return err
		}
	}

	return nil
}

// messageRowToItem converts a MessageRow to a DynamoDB item.
func messageRowToItem(row contextmgr.MessageRow) (*MessageItem, error) {
	msgBytes, err := sonic.Marshal(row.Message)
	if err != nil {
		return nil, fmt.Errorf("marshal message: %w", err)
	}

	return &MessageItem{
		PK:      messagePK(row.UID, row.Lane),
		SK:      messageSK(row.Seq),
		UID:     string(row.UID),
		Lane:    string(row.Lane),
		Seq:     row.Seq,
		Message: msgBytes,
		Type:    "MESSAGE",
	}, nil
}

// itemToMessageRow converts a DynamoDB item to a MessageRow.
func itemToMessageRow(item *MessageItem) (*contextmgr.MessageRow, error) {
	var msg message.Message
	if err := sonic.Unmarshal(item.Message, &msg); err != nil {
		return nil, fmt.Errorf("unmarshal message: %w", err)
	}

	return &contextmgr.MessageRow{
		UID:     common.ContextUID(item.UID),
		Lane:    contextmgr.Lane(item.Lane),
		Seq:     item.Seq,
		Message: &msg,
	}, nil
}
