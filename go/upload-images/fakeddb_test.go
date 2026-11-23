package main

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// fakeDDB is an in-memory, single-table ddbAPI holding records keyed by
// "id". Query matches the ":i" value against "identifier" and returns
// every attribute in one page.
type fakeDDB struct {
	mu    sync.Mutex
	items map[string]map[string]types.AttributeValue
	// beforeUpdate, if set, runs inside UpdateItem before the condition
	// is checked, to simulate a concurrent change.
	beforeUpdate func(items map[string]map[string]types.AttributeValue)
	// failAfterUpdate makes UpdateItem apply the update, then return an
	// error, as when the response is lost.
	failAfterUpdate bool
	queries         int
	updates         int
	gets            int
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

func (f *fakeDDB) GetItem(_ context.Context, in *dynamodb.GetItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.GetItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	id := in.Key["id"].(*types.AttributeValueMemberS).Value
	item, ok := f.items[id]
	if !ok {
		return &dynamodb.GetItemOutput{}, nil
	}
	return &dynamodb.GetItemOutput{Item: maps.Clone(item)}, nil
}

// UpdateItem evaluates ConditionExpression as clauses joined by AND, each
// one of attribute_exists(n), attribute_not_exists(n),
// attribute_type(n, :v) or n = :v, and UpdateExpression as
// "SET n = :v, ... REMOVE n, ...".
func (f *fakeDDB) UpdateItem(_ context.Context, in *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates++
	if f.beforeUpdate != nil {
		f.beforeUpdate(f.items)
	}
	cond := aws.ToString(in.ConditionExpression)
	if !strings.Contains(cond, "attribute_exists(#id)") {
		return nil, fmt.Errorf("fake: condition doesn't require the record to exist")
	}
	name := func(n string) string { return in.ExpressionAttributeNames[strings.TrimSpace(n)] }
	val := func(v string) types.AttributeValue { return in.ExpressionAttributeValues[strings.TrimSpace(v)] }
	id := in.Key["id"].(*types.AttributeValueMemberS).Value
	item := f.items[id] // nil if missing
	for _, c := range strings.Split(cond, " AND ") {
		c = strings.TrimSpace(c)
		var ok bool
		switch {
		case strings.HasPrefix(c, "attribute_exists("):
			_, ok = item[name(strings.TrimSuffix(strings.TrimPrefix(c, "attribute_exists("), ")"))]
		case strings.HasPrefix(c, "attribute_not_exists("):
			_, has := item[name(strings.TrimSuffix(strings.TrimPrefix(c, "attribute_not_exists("), ")"))]
			ok = !has
		case strings.HasPrefix(c, "attribute_type("):
			n, v, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(c, "attribute_type("), ")"), ",")
			want := val(v).(*types.AttributeValueMemberS).Value
			switch item[name(n)].(type) {
			case *types.AttributeValueMemberNULL:
				ok = want == "NULL"
			case *types.AttributeValueMemberS:
				ok = want == "S"
			}
		default:
			n, v, found := strings.Cut(c, " = ")
			if !found {
				return nil, fmt.Errorf("fake: can't evaluate %q", c)
			}
			ok = reflect.DeepEqual(item[name(n)], val(v))
		}
		if !ok {
			return nil, &types.ConditionalCheckFailedException{Message: aws.String("The conditional request failed")}
		}
	}
	upd := aws.ToString(in.UpdateExpression)
	set, remove := upd, ""
	if i := strings.Index(upd, "REMOVE "); i >= 0 {
		set, remove = upd[:i], upd[i+len("REMOVE "):]
	}
	if set = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(set), "SET ")); set != "" {
		for _, a := range strings.Split(set, ",") {
			n, v, _ := strings.Cut(a, " = ")
			item[name(n)] = val(v)
		}
	}
	if remove = strings.TrimSpace(remove); remove != "" {
		for _, n := range strings.Split(remove, ",") {
			delete(item, name(n))
		}
	}
	if f.failAfterUpdate {
		return nil, fmt.Errorf("fake: response lost")
	}
	return &dynamodb.UpdateItemOutput{}, nil
}
