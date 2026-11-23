package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target is one S3 destination. Every selected local file is uploaded once
// to each of the preservation and access targets.
type Target struct {
	// Bucket is the destination bucket. A bucket name containing dots is
	// addressed path-style, since its virtual-hosted name would fail TLS.
	Bucket string `yaml:"bucket"`
	// KeyTemplate builds the object key. See placeholders.
	KeyTemplate string `yaml:"key_template"`
}

// AccessTarget is the access bucket: a Target whose uploads are also
// recorded in DynamoDB.
type AccessTarget struct {
	Target `yaml:",inline"`
	// ThumbnailURLTemplate builds the URL stored in the record's
	// thumbnail_path. It takes the key placeholders plus {key}, the
	// rendered access key.
	ThumbnailURLTemplate string `yaml:"thumbnail_url_template"`
}

// DynamoDBConfig names the table whose records' thumbnail_path is kept in
// step with the access bucket.
type DynamoDBConfig struct {
	Table string `yaml:"table"`
	// Index is the global secondary index keyed on "identifier".
	Index string `yaml:"index"`
}

type Config struct {
	// SourceDir is the local directory holding the images. It is not
	// searched recursively.
	SourceDir string `yaml:"source_dir"`
	// Collection is substituted for {collection} in key templates.
	Collection string `yaml:"collection"`
	// IdentifierPattern is matched against each file name without its
	// extension; its first capture group is {identifier}. Files that don't
	// match are not uploaded.
	IdentifierPattern string `yaml:"identifier_pattern"`
	// Extensions lists the file extensions (case-insensitive) to upload.
	Extensions []string `yaml:"extensions"`
	// Region is the AWS region. When empty, it comes from the AWS
	// environment/profile.
	Region string `yaml:"region"`
	// Concurrency is the number of goroutines uploading in parallel.
	Concurrency int `yaml:"concurrency"`
	// PartSizeMB is the multipart upload part size, in MiB.
	PartSizeMB int64 `yaml:"part_size_mb"`
	// MultipartThresholdMB is the file size, in MiB, from which uploads
	// are multipart.
	MultipartThresholdMB int64 `yaml:"multipart_threshold_mb"`
	// OutputDir receives the CSV report.
	OutputDir string `yaml:"output_dir"`
	// Preservation is uploaded to first. If it fails, the access upload
	// and DynamoDB update for that file are cancelled.
	Preservation Target `yaml:"preservation_bucket"`
	// Access is uploaded to second, then the record's thumbnail_path is
	// updated to point at it.
	Access   AccessTarget   `yaml:"access_bucket"`
	DynamoDB DynamoDBConfig `yaml:"dynamodb"`

	identifierRE *regexp.Regexp
}

// placeholders are the names a key template may use, in {braces}.
var placeholders = map[string]bool{
	"collection": true, // Config.Collection
	"identifier": true, // first capture group of IdentifierPattern
	"basename":   true, // file name without its extension
	"filename":   true, // full file name
	"ext":        true, // extension without the dot, as written
}

var placeholderRE = regexp.MustCompile(`\{([a-z_]+)\}`)

// urlPlaceholders are the names a thumbnail URL template may use: the key
// placeholders plus {key}, the rendered access key.
var urlPlaceholders = map[string]bool{"key": true}

func init() {
	for p := range placeholders {
		urlPlaceholders[p] = true
	}
}

// renderKey fills a key template's placeholders from vars.
func renderKey(tmpl string, vars map[string]string) string {
	return placeholderRE.ReplaceAllStringFunc(tmpl, func(m string) string {
		return vars[m[1:len(m)-1]]
	})
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if err := c.resolve(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// resolve validates c and fills in defaults.
func (c *Config) resolve() error {
	if c.SourceDir == "" {
		return errors.New("source_dir is required")
	}
	c.SourceDir = expandHome(c.SourceDir)
	if c.IdentifierPattern == "" {
		return errors.New("identifier_pattern is required")
	}
	re, err := regexp.Compile(c.IdentifierPattern)
	if err != nil {
		return fmt.Errorf("identifier_pattern: %w", err)
	}
	if re.NumSubexp() < 1 {
		return errors.New("identifier_pattern needs a capture group for {identifier}")
	}
	c.identifierRE = re
	if len(c.Extensions) == 0 {
		c.Extensions = []string{".png"}
	}
	for i, e := range c.Extensions {
		c.Extensions[i] = "." + strings.TrimPrefix(strings.ToLower(e), ".")
	}
	if c.Concurrency < 1 {
		c.Concurrency = 16
	}
	if c.PartSizeMB < 1 {
		c.PartSizeMB = 8
	}
	if c.MultipartThresholdMB < 1 {
		c.MultipartThresholdMB = 16
	}
	if c.OutputDir == "" {
		c.OutputDir = "output"
	}
	c.OutputDir = expandHome(c.OutputDir)
	if err := c.checkTemplate("preservation_bucket.key_template", c.Preservation.KeyTemplate, placeholders); err != nil {
		return err
	}
	if c.Preservation.Bucket == "" {
		return errors.New("preservation_bucket.bucket is required")
	}
	if err := c.checkTemplate("access_bucket.key_template", c.Access.KeyTemplate, placeholders); err != nil {
		return err
	}
	if c.Access.Bucket == "" {
		return errors.New("access_bucket.bucket is required")
	}
	if err := c.checkTemplate("access_bucket.thumbnail_url_template", c.Access.ThumbnailURLTemplate, urlPlaceholders); err != nil {
		return err
	}
	if c.DynamoDB.Table == "" {
		return errors.New("dynamodb.table is required")
	}
	if c.DynamoDB.Index == "" {
		c.DynamoDB.Index = "Identifier"
	}
	return nil
}

// checkTemplate validates a key or URL template named name, allowing the
// placeholders in allowed.
func (c *Config) checkTemplate(name, tmpl string, allowed map[string]bool) error {
	if tmpl == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.HasPrefix(tmpl, "/") {
		return fmt.Errorf("%s must not start with /", name)
	}
	for _, m := range placeholderRE.FindAllStringSubmatch(tmpl, -1) {
		if !allowed[m[1]] {
			return fmt.Errorf("%s: unknown placeholder {%s}", name, m[1])
		}
	}
	if strings.Contains(tmpl, "{collection}") && c.Collection == "" {
		return fmt.Errorf("%s uses {collection} but collection is empty", name)
	}
	return nil
}
