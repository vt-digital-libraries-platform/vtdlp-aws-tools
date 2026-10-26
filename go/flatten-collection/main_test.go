package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func testConfig() *Config {
	return &Config{
		Subdir:            "Access",
		Extensions:        []string{".tif"},
		Concurrency:       4,
		ManifestFile:      "flatten_manifest.json",
		IdentifierPattern: `^(.+)\d{3}$`,
	}
}

// fixture is a Store plus ways to seed it with files and list them back.
type fixture struct {
	st Store
	// put creates each file, its contents being its own path.
	put func(t *testing.T, paths ...string)
	// list returns every file, relative to the root, sorted.
	list func(t *testing.T) []string
}

func localFixture(t *testing.T) fixture {
	root := t.TempDir()
	return fixture{
		st: localStore{root: root},
		put: func(t *testing.T, paths ...string) {
			t.Helper()
			for _, p := range paths {
				full := filepath.Join(root, p)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(p), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		},
		list: func(t *testing.T) []string {
			t.Helper()
			var out []string
			filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					t.Fatal(err)
				}
				if d.Type().IsRegular() {
					rel, _ := filepath.Rel(root, p)
					out = append(out, filepath.ToSlash(rel))
				}
				return nil
			})
			sort.Strings(out)
			return out
		},
	}
}

const testPrefix = "backups/glink"

func s3Fixture(t *testing.T) (fixture, *fakeS3, *s3Store) {
	f := newFakeS3()
	st := newS3Store(context.Background(), f, "bucket", testPrefix)
	return fixture{
		st: st,
		put: func(t *testing.T, paths ...string) {
			for _, p := range paths {
				f.objects[testPrefix+"/"+p] = fakeObject{data: []byte(p)}
			}
		},
		list: func(t *testing.T) []string {
			var out []string
			for _, k := range f.keys() {
				if strings.HasSuffix(k, "/") {
					continue // folder marker
				}
				out = append(out, strings.TrimPrefix(k, testPrefix+"/"))
			}
			return out
		},
	}, f, st
}

// eachStore runs fn against the local filesystem and against S3.
func eachStore(t *testing.T, fn func(t *testing.T, fx fixture)) {
	t.Run("local", func(t *testing.T) { fn(t, localFixture(t)) })
	t.Run("s3", func(t *testing.T) {
		fx, _, _ := s3Fixture(t)
		fn(t, fx)
	})
}

func TestFlattenThenExpand_RoundTrips(t *testing.T) {
	eachStore(t, func(t *testing.T, fx fixture) {
		original := []string{
			"a001/Access/a001001.tif",
			"a001/Access/a001002.TIF",
			"b002/Access/b002001.tif",
			"notes.csv",
			"targets/t1.tif",
		}
		fx.put(t, original...)
		cfg := testConfig()

		res, err := Flatten(cfg, fx.st, false)
		if err != nil || len(res.Errors) > 0 {
			t.Fatalf("flatten: %v %v", err, res.Errors)
		}
		want := []string{"a001001.tif", "a001002.TIF", "b002001.tif", "flatten_manifest.json", "notes.csv", "targets/t1.tif"}
		if got := fx.list(t); !reflect.DeepEqual(got, want) {
			t.Fatalf("after flatten got %v, want %v", got, want)
		}
		wantRemoved := []string{"a001", "a001/Access", "b002", "b002/Access"}
		if !reflect.DeepEqual(res.Removed, wantRemoved) {
			t.Errorf("removed %v, want %v", res.Removed, wantRemoved)
		}
		for _, d := range []string{"a001", "b002"} {
			if ok, _ := fx.st.IsDir(d); ok {
				t.Errorf("%s should have been removed", d)
			}
		}

		res, err = Expand(cfg, fx.st, false)
		if err != nil || len(res.Errors) > 0 {
			t.Fatalf("expand: %v %v", err, res.Errors)
		}
		if got := fx.list(t); !reflect.DeepEqual(got, original) {
			t.Fatalf("after expand got %v, want %v", got, original)
		}
	})
}

func TestFlatten_KeepsNonEmptyDirsAndRefusesCollisions(t *testing.T) {
	eachStore(t, func(t *testing.T, fx fixture) {
		fx.put(t,
			"a001/Access/a001001.tif",
			"a001/Access/readme.txt",
			"b002/Access/a001001.tif", // same name as a001's file
			"c003/Access/c003001.tif",
			"c003001.tif", // already at the root
		)

		res, err := Flatten(testConfig(), fx.st, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Moved) != 1 || len(res.Errors) != 2 {
			t.Fatalf("moved %v, errors %v; want 1 move and 2 collisions", res.Moved, res.Errors)
		}
		got := fx.list(t)
		for _, p := range []string{"a001/Access/readme.txt", "c003/Access/c003001.tif"} {
			if !slices.Contains(got, p) {
				t.Errorf("%s should be untouched; have %v", p, got)
			}
		}
	})
}

func TestExpand_UsesIdentifierPatternWithoutManifest(t *testing.T) {
	eachStore(t, func(t *testing.T, fx fixture) {
		fx.put(t, "x123001.tif", "x123002.tif", "ab.tif", "other.csv")

		res, err := Expand(testConfig(), fx.st, false)
		if err != nil || len(res.Errors) > 0 {
			t.Fatalf("expand: %v %v", err, res.Errors)
		}
		want := []string{"ab.tif", "other.csv", "x123/Access/x123001.tif", "x123/Access/x123002.tif"}
		if got := fx.list(t); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if len(res.Skipped) != 1 {
			t.Errorf("skipped %v; want ab.tif skipped", res.Skipped)
		}
	})
}

func TestDryRun_ChangesNothing(t *testing.T) {
	eachStore(t, func(t *testing.T, fx fixture) {
		files := []string{"a001/Access/a001001.tif"}
		fx.put(t, files...)

		res, err := Flatten(testConfig(), fx.st, true)
		if err != nil || len(res.Moved) != 1 {
			t.Fatalf("flatten dry run: %v moved %v", err, res.Moved)
		}
		if got := fx.list(t); !reflect.DeepEqual(got, files) {
			t.Fatalf("dry run changed files: %v", got)
		}
	})
}

func TestS3_FlattenRemovesFolderMarkers(t *testing.T) {
	fx, f, _ := s3Fixture(t)
	fx.put(t, "a001/", "a001/Access/", "a001/Access/a001001.tif")

	res, err := Flatten(testConfig(), fx.st, false)
	if err != nil || len(res.Errors) > 0 {
		t.Fatalf("flatten: %v %v", err, res.Errors)
	}
	want := []string{testPrefix + "/a001001.tif", testPrefix + "/flatten_manifest.json"}
	if got := f.keys(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got keys %v, want %v", got, want)
	}
}

func TestS3_MoveCopiesLargeObjectsInParts(t *testing.T) {
	fx, f, st := s3Fixture(t)
	st.maxCopy, st.partSize = 4, 3
	data := []byte("0123456789")
	f.objects[testPrefix+"/a001/Access/a001001.tif"] = fakeObject{data: data, storageClass: types.StorageClassGlacierIr}

	res, err := Flatten(testConfig(), fx.st, false)
	if err != nil || len(res.Errors) > 0 {
		t.Fatalf("flatten: %v %v", err, res.Errors)
	}
	got := f.objects[testPrefix+"/a001001.tif"]
	if string(got.data) != string(data) || got.storageClass != types.StorageClassGlacierIr {
		t.Errorf("got %q (%s), want %q (%s)", got.data, got.storageClass, data, types.StorageClassGlacierIr)
	}
	if f.copies != 0 || f.partCopies != 4 {
		t.Errorf("CopyObject %d, UploadPartCopy %d; want 0 and 4", f.copies, f.partCopies)
	}
}

func TestS3_MoveKeepsStorageClass(t *testing.T) {
	fx, f, _ := s3Fixture(t)
	f.objects[testPrefix+"/x123001.tif"] = fakeObject{data: []byte("x"), storageClass: types.StorageClassStandardIa}

	if _, err := Expand(testConfig(), fx.st, false); err != nil {
		t.Fatal(err)
	}
	if got := f.objects[testPrefix+"/x123/Access/x123001.tif"].storageClass; got != types.StorageClassStandardIa {
		t.Errorf("storage class %q, want %q", got, types.StorageClassStandardIa)
	}
}

func TestParseS3URL(t *testing.T) {
	for in, want := range map[string][2]string{
		"s3://bkt":             {"bkt", ""},
		"s3://bkt/":            {"bkt", ""},
		"s3://bkt/a/b/glink/":  {"bkt", "a/b/glink"},
		"s3://bkt/media/glink": {"bkt", "media/glink"},
	} {
		b, p, err := parseS3URL(in)
		if err != nil || b != want[0] || p != want[1] {
			t.Errorf("%s: got %q %q %v, want %q %q", in, b, p, err, want[0], want[1])
		}
	}
	if _, _, err := parseS3URL("s3:///x"); err == nil {
		t.Error("want error for a URL without a bucket")
	}
}

func TestResolveRoot(t *testing.T) {
	cfg := &Config{RootPath: "/data/{collection_identifier}/media", CollectionIdentifier: "glink"}
	if got, _ := cfg.resolveRoot(); got != "/data/glink/media" {
		t.Errorf("got %q", got)
	}
	cfg.RootPath = "s3://bkt/{collection_identifier}"
	if got, _ := cfg.resolveRoot(); got != "s3://bkt/glink" {
		t.Errorf("got %q", got)
	}
	cfg.CollectionIdentifier = ""
	if _, err := cfg.resolveRoot(); err == nil {
		t.Error("want error when collection_identifier is missing")
	}
}
