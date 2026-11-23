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

// sync sets the thumbnail_path of the one record with identifier to url,
// unless it already holds it, and returns the action and the value it had
// ("" if missing). In a dry run it only reads.
//
// The write is conditioned on thumbnail_path still holding the value read,
// so a concurrent change fails instead of being overwritten.
func (r *records) sync(ctx context.Context, identifier, url string, dryRun bool) (DDBAction, string, error) {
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
			return DDBFail, "", fmt.Errorf("query %s for %s: %w", r.table, identifier, err)
		}
		items = append(items, page.Items...)
	}
	switch len(items) {
	case 0:
		return DDBFail, "", fmt.Errorf("no record in %s has identifier %s", r.table, identifier)
	case 1:
	default:
		return DDBFail, "", fmt.Errorf("%d records in %s have identifier %s", len(items), r.table, identifier)
	}
	item := items[0]
	id, ok := item["id"].(*types.AttributeValueMemberS)
	if !ok {
		return DDBFail, "", fmt.Errorf("record for %s has no string id", identifier)
	}

	names := map[string]string{"#t": "thumbnail_path", "#u": "updatedAt", "#id": "id"}
	values := map[string]types.AttributeValue{
		":new": &types.AttributeValueMemberS{Value: url},
		":now": &types.AttributeValueMemberS{Value: amplifyTime(r.now())},
	}
	// attribute_exists(id) stops UpdateItem from creating a record that
	// was deleted after the query.
	var cond, old string
	switch v := item["thumbnail_path"].(type) {
	case nil:
		cond = "attribute_exists(#id) AND attribute_not_exists(#t)"
	case *types.AttributeValueMemberNULL:
		cond = "attribute_exists(#id) AND attribute_type(#t, :null)"
		values[":null"] = &types.AttributeValueMemberS{Value: "NULL"}
	case *types.AttributeValueMemberS:
		if v.Value == url {
			return DDBSkipCurrent, v.Value, nil
		}
		old = v.Value
		cond = "attribute_exists(#id) AND #t = :old"
		values[":old"] = v
	default:
		return DDBFail, "", fmt.Errorf("record %s: thumbnail_path is not a string", id.Value)
	}
	if dryRun {
		return DDBUpdate, old, nil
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
		return DDBFail, old, fmt.Errorf("record %s changed or was deleted after it was read; not updated", id.Value)
	}
	if err != nil {
		return DDBFail, old, fmt.Errorf("update record %s: %w", id.Value, err)
	}
	return DDBUpdate, old, nil
}
