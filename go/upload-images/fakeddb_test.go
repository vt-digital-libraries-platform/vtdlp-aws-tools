package main

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// fakeDDB is an in-memory, single-table ddbAPI holding records keyed by
// "id". Query matches the ":i" value against "identifier" and returns
// every attribute in one page. UpdateItem evaluates the condition forms
// records.sync writes: the record must exist, and thumbnail_path must
// equal ":old", be NULL when ":null" is given, or else be absent.
type fakeDDB struct {
	mu    sync.Mutex
	items map[string]map[string]types.AttributeValue
	// beforeUpdate, if set, runs inside UpdateItem before the condition
	// is checked, to simulate a concurrent change.
	beforeUpdate func(items map[string]map[string]types.AttributeValue)
	queries      int
	updates      int
}

func newFakeDDB() *fakeDDB {
	return &fakeDDB{items: map[string]map[string]types.AttributeValue{}}
}

// add stores a record. A thumbnail of nil leaves thumbnail_path out.
func (f *fakeDDB) add(id, identifier string, thumbnail any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := map[string]types.AttributeValue{
		"id":         &types.AttributeValueMemberS{Value: id},
		"identifier": &types.AttributeValueMemberS{Value: identifier},
	}
	switch v := thumbnail.(type) {
	case nil:
	case string:
		item["thumbnail_path"] = &types.AttributeValueMemberS{Value: v}
	case types.AttributeValue:
		item["thumbnail_path"] = v
	}
	f.items[id] = item
}

// attr returns a record's string attribute, and whether it is one.
func (f *fakeDDB) attr(id, name string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.items[id][name].(*types.AttributeValueMemberS)
	if !ok {
		return "", false
	}
	return v.Value, true
}

func (f *fakeDDB) Query(_ context.Context, in *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries++
	if aws.ToString(in.IndexName) != "Identifier" {
		return nil, fmt.Errorf("fake: no index %q", aws.ToString(in.IndexName))
	}
	want := in.ExpressionAttributeValues[":i"].(*types.AttributeValueMemberS).Value
	out := &dynamodb.QueryOutput{}
	for _, item := range f.items {
		if s, ok := item["identifier"].(*types.AttributeValueMemberS); ok && s.Value == want {
			out.Items = append(out.Items, item)
		}
	}
	return out, nil
}

func (f *fakeDDB) UpdateItem(_ context.Context, in *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates++
	if f.beforeUpdate != nil {
		f.beforeUpdate(f.items)
	}
	if !strings.Contains(aws.ToString(in.ConditionExpression), "attribute_exists(#id)") {
		return nil, fmt.Errorf("fake: condition doesn't require the record to exist")
	}
	failed := &types.ConditionalCheckFailedException{Message: aws.String("The conditional request failed")}
	id := in.Key["id"].(*types.AttributeValueMemberS).Value
	item, ok := f.items[id]
	if !ok {
		return nil, failed
	}
	cur := item["thumbnail_path"]
	vals := in.ExpressionAttributeValues
	switch {
	case vals[":old"] != nil:
		c, ok := cur.(*types.AttributeValueMemberS)
		if !ok || c.Value != vals[":old"].(*types.AttributeValueMemberS).Value {
			return nil, failed
		}
	case vals[":null"] != nil:
		if _, ok := cur.(*types.AttributeValueMemberNULL); !ok {
			return nil, failed
		}
	default:
		if cur != nil {
			return nil, failed
		}
	}
	item["thumbnail_path"] = vals[":new"]
	item["updatedAt"] = vals[":now"]
	return &dynamodb.UpdateItemOutput{}, nil
}
