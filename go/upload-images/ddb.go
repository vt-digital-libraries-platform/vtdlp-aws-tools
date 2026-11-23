package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// ddbAPI is the subset of *dynamodb.Client the tool uses.
type ddbAPI interface {
	dynamodb.QueryAPIClient
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
	GetItem(context.Context, *dynamodb.GetItemInput, ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error)
}

// DDBAction is what was (or, in a dry run, would be) done to a record's
// thumbnail_path. It is empty when the record wasn't checked.
type DDBAction string

const (
	// DDBUpdate: thumbnail_path was missing or different, and was set.
	DDBUpdate DDBAction = "update"
	// DDBSkipCurrent: thumbnail_path already held the URL.
	DDBSkipCurrent DDBAction = "skip-current"
	// DDBFail: see the result's error.
	DDBFail DDBAction = "fail"
)

// records keeps the thumbnail_path of Archive records in step with the
// access bucket.
type records struct {
	client ddbAPI
	table  string
	index  string // GSI keyed on "identifier"
	now    func() time.Time
}

// amplifyTime formats t as Amplify's AWSDateTime, as in updatedAt.
func amplifyTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// How thumbnail_path was held before an update.
const (
	ThumbMissing = "missing"
	ThumbNull    = "null"
	ThumbString  = "string"
)

// syncResult is what records.sync found and did.
type syncResult struct {
	Action DDBAction
	// RecordID is the record's id, once it was found.
	RecordID string
	// OldState is ThumbMissing, ThumbNull or ThumbString; Old is the old
	// string ("" unless ThumbString). OldUpdatedAt is updatedAt as read.
	OldState     string
	Old          string
	OldUpdatedAt string
	// NewUpdatedAt is the updatedAt written (or, in a dry run, that
	// would be).
	NewUpdatedAt string
}

// sync sets the thumbnail_path of the one record with identifier to url,
// unless it already holds it, and returns the action and what the record
// held before. In a dry run it only reads.
//
// The write is conditioned on thumbnail_path still holding the value read,
// so a concurrent change fails instead of being overwritten. beforeWrite,
// if not nil, is called with the planned update just before it is sent.
func (r *records) sync(ctx context.Context, identifier, url string, dryRun bool, beforeWrite func(syncResult)) (syncResult, error) {
	res, err := r.syncRecord(ctx, identifier, url, dryRun, beforeWrite)
	if err != nil {
		res.Action = DDBFail
	}
	return res, err
}

// syncRecord is sync without setting the action to fail on error.
func (r *records) syncRecord(ctx context.Context, identifier, url string, dryRun bool, beforeWrite func(syncResult)) (syncResult, error) {
	var res syncResult
	var items []map[string]types.AttributeValue
	p := dynamodb.NewQueryPaginator(r.client, &dynamodb.QueryInput{
		TableName:                 aws.String(r.table),
		IndexName:                 aws.String(r.index),
		KeyConditionExpression:    aws.String("#i = :i"),
		ExpressionAttributeNames:  map[string]string{"#i": "identifier"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":i": &types.AttributeValueMemberS{Value: identifier}},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return res, fmt.Errorf("query %s for %s: %w", r.table, identifier, err)
		}
		items = append(items, page.Items...)
	}
	switch len(items) {
	case 0:
		return res, fmt.Errorf("no record in %s has identifier %s", r.table, identifier)
	case 1:
	default:
		return res, fmt.Errorf("%d records in %s have identifier %s", len(items), r.table, identifier)
	}
	item := items[0]
	id, ok := item["id"].(*types.AttributeValueMemberS)
	if !ok {
		return res, fmt.Errorf("record for %s has no string id", identifier)
	}
	res.RecordID = id.Value

	names := map[string]string{"#t": "thumbnail_path", "#u": "updatedAt", "#id": "id"}
	now := amplifyTime(r.now())
	values := map[string]types.AttributeValue{
		":new": &types.AttributeValueMemberS{Value: url},
		":now": &types.AttributeValueMemberS{Value: now},
	}
	// attribute_exists(id) stops UpdateItem from creating a record that
	// was deleted after the query.
	if u, ok := item["updatedAt"].(*types.AttributeValueMemberS); ok {
		res.OldUpdatedAt = u.Value
	}
	var cond string
	switch v := item["thumbnail_path"].(type) {
	case nil:
		res.OldState = ThumbMissing
		cond = "attribute_exists(#id) AND attribute_not_exists(#t)"
	case *types.AttributeValueMemberNULL:
		res.OldState = ThumbNull
		cond = "attribute_exists(#id) AND attribute_type(#t, :null)"
		values[":null"] = &types.AttributeValueMemberS{Value: "NULL"}
	case *types.AttributeValueMemberS:
		res.OldState, res.Old = ThumbString, v.Value
		if v.Value == url {
			res.Action = DDBSkipCurrent
			return res, nil
		}
		cond = "attribute_exists(#id) AND #t = :old"
		values[":old"] = v
	default:
		return res, fmt.Errorf("record %s: thumbnail_path is not a string", id.Value)
	}
	res.Action, res.NewUpdatedAt = DDBUpdate, now
	if dryRun {
		return res, nil
	}
	if beforeWrite != nil {
		beforeWrite(res)
	}
	_, err := r.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(r.table),
		Key:                       map[string]types.AttributeValue{"id": id},
		UpdateExpression:          aws.String("SET #t = :new, #u = :now"),
		ConditionExpression:       aws.String(cond),
		ExpressionAttributeNames:  names,
		ExpressionAttributeValues: values,
	})
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return res, fmt.Errorf("record %s changed or was deleted after it was read; not updated", id.Value)
	}
	if err != nil {
		return res, fmt.Errorf("update record %s: %w", id.Value, err)
	}
	return res, nil
}
