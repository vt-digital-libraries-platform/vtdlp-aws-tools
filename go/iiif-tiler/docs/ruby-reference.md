# iiif_s3 0.1.0 + create_iiif_s3.rb: on-disk output spec (for the Go port)

Sources read:
- Gem `iiif_s3` 0.1.0 from rubygems.org (lib/iiif_s3/*.rb)
- iiif_s3_docker/create_iiif_s3.rb, createiiif.sh, lib/iiif_s3/*_override.rb, docs/0[1-3]*.md, test/*
- go/iiif-infoFile-modifier/ (branch iiif-infoFile-modifier) {main.go,corrected_info.json,incorrect_info.json}

Verified empirically: local ImageMagick 6.9.12-98 for resize rounding, crop edge cases and JPEG quality/sampling. In the cached `ruby:2.7` image (Ruby 2.7.8, json 2.3.0) I ran only stdlib `URI::DEFAULT_PARSER.escape` and `JSON.pretty_generate`. Gem code itself was not executed.

Key: `B` = base_url (`-b`, DEST_URL), `P` = config prefix, `I` = item id, `n` = page number (1-based), `OUT` = `tmp` (output_dir, relative to the job's cwd).

---

> Decisions that diverge from this behaviour are recorded in [README.md](README.md) (D9, D11, D13, D16, D17).

## 0. How the caller sets things up

- Config: `image_directory_name="tiles"`, `output_dir="tmp"`, `variants={"reference"=>600,"access"=>1200}` (insertion order matters), `upload_to_s3=false`, `base_url=B`. Gem defaults are also in effect: `tile_width=512`, `tile_scale_factors=[1,2,4,8]`, `thumbnail_size=250`, `use_extensions=true`. `image_types` and `document_file_types` are ignored by Config.
- `image_folder_path` = `-i` arg (createiiif.sh passes `${ACCESS_DIR}/`, with a trailing slash).
- `@input_folder = image_folder_path[image_folder_path.index(collection_identifier)..]`. This starts at the first occurrence of `-c`. A nil or empty `-c` gives index 0.
- `prefix = "#{dest_root}/#{@input_folder.split('/')[0..-3].join('/')}"`. Config then prepends `/` if the string doesn't start with one. Ruby `split('/')` drops trailing empty fields, so a trailing slash makes no difference.
- `I = @input_folder.split('/')[-2]`, the folder above `Access`.
  - Example: `-c harnesscoll -i harnesscoll/item001/Access/ -r federated` gives `P="/federated/harnesscoll"` and `I="item001"`.
  - Example: `-c Ms1990_025 -i Ms1990_025/Box1/F2/item7/Access/ -r federated` gives `P="/federated/Ms1990_025/Box1/F2"` and `I="item7"`.
- Images come from `Dir[image_folder_path + "*"]`:
  - the glob skips dotfiles
  - the extension check is case-insensitive and allows `.bmp .gif .jpg .jpeg .png .tif .tiff` (Go drops `.bmp`, D4)
  - `.sort` sorts by plain byte order, so `p10` comes before `p2`. Go's `sort.Strings` gives the same order.
  - page `n` = index + 1
- Each ImageRecord gets: `path`, `id=I`, `label=title`, `description=desc`, `page_number=n`, `is_document=false`, `section="p#{n}"`, `section_label="Page #{n}"`. `is_master` is silently dropped because ImageRecord has no `is_master=` writer. `is_primary` falls back to `page_number == 1`, which gives the same result.
- `get_metadata`:
  - downloads/copies the CSV to `OUT/<csv basename>` on every image. That file sits outside `OUT/P`, so the later `aws s3 sync tmp/<DEST_PREFIX>/` never uploads it.
  - reads the CSV with BOM stripping and headers.
  - returns `[title, description]` from the first row where `identifier == I` (exact match, no trimming).
  - if nothing matches, or the `identifier` header is missing, or any error occurs, both values are nil.
  - Ruby CSV turns an unquoted empty field into nil and a quoted `""` into `""`.
- Directories the script creates: `OUT/P/` only. Its "img_dir" calculation strips the last segment, so it never creates `tiles/`. This is harmless.

## 1. On-disk layout for one item with N images

The image base id is not escaped: `IMG(n) = "#{B}#{P}/tiles/#{I}-#{n}"`. On disk it lives at `OUT/P/tiles/I-n`.

```
OUT/P/tiles/I-n/info.json
OUT/P/tiles/I-n/full/full/0/default.jpg                  # full size, re-encoded as JPEG
OUT/P/tiles/I-n/full/{tw},/0/default.jpg                 # thumbnail (fits in 250x250), tw = actual width
OUT/P/tiles/I-n/full/{rw},/0/default.jpg                 # "reference" (fits in 600x600)
OUT/P/tiles/I-n/full/{aw},/0/default.jpg                 # "access" (fits in 1200x1200)
OUT/P/tiles/I-n/{x},{y},{w},{h}/{xSize},/0/default.jpg   # tiles, see section 2
OUT/P/I/manifest.json
OUT/P/I/sequence/default.json
OUT/P/I/canvas/p{n}.json         # one per image
OUT/P/I/annotation/p{n}.json     # one per image
OUT/P/collection/top.json
OUT/<csv basename>               # artifact of get_metadata, not uploaded
```
After the Ruby step, createiiif.sh also copies the CSV to `tmp/<DEST_PREFIX>/<COLLECTION_IDENTIFIER>/<csv>`, then syncs `tmp/<DEST_PREFIX>/` to S3.

### ID construction
- `generate_id(path) = URI.escape("#{B}#{P}/#{path}" + ".json")`. `use_extensions` is true.
  - manifest: `generate_id("#{I}/manifest")` gives `B P/I/manifest.json`
  - sequence: `generate_id("#{I}/sequence/default")`
  - canvas: `generate_id("#{I}/canvas/p#{n}")`
  - annotation: `generate_id("#{I}/annotation/p#{n}")`
  - collection: `generate_id("collection/top")`
- `URI.escape` is Ruby's RFC2396 parser, the same as `URI::DEFAULT_PARSER.escape`:
  - Every byte outside this set becomes `%XX` with uppercase hex, one per UTF-8 byte: `` A-Za-z0-9 - _ . ! ~ * ' ( ) ; / ? : @ & = + $ , [ ] ``
  - `%` is escaped too, so already-escaped input gets double-escaped.
  - Verified: `"a b/%41/#frag/[x]/é/|\^`{}\"<>"` becomes `a%20b/%2541/%23frag/[x]/%C3%A9/%7C%5C%5E%60%7B%7D%22%3C%3E`.
  - The whole string is escaped, base_url included.
- The info.json `@id` is `URI.escape(IMG(n))`, with no `.json`.
- Variant `id` is `IMG(n)`, not escaped. Variant `uri` is `IMG(n) + filestring + "/default.jpg"`, also not escaped. Both go into the manifest unescaped.
- JSON file disk path: `get_data_path` = the escaped `@id`, with every literal occurrence of `B` replaced by `OUT`. If the id needed escaping, the JSON files land at escaped paths (for example `%20`) while the JPEGs and info.json are at raw paths.
- A trailing slash on `B` produces `//` in URLs.

## 2. Tiles

Builder#generate_tiles uses the full variant's `width`/`height` (W, H) and `tw=512`. The loop runs `s` over `[1,2,4,8]` (always all four, regardless of image size). Inside it, `tileY` goes over `0..floor(H/(512*s))` inclusive, and inside that, `tileX` goes over `0..floor(W/(512*s))` inclusive:
```
x = tileX*512*s ; y = tileY*512*s
w = 512*s ; h = 512*s ; xSize = 512 ; ySize = 512
if x + w > W: w = W - x ; xSize = ceil(w / s)
if y + h > H: h = H - y ; ySize = ceil(h / s)
path = OUT/P/tiles/I-n/{x},{y},{w},{h}/{xSize},/0/default.jpg
```
- The path always uses the computed `xSize`, never the actual output width.
- Order: s ascending, then Y, then X. An existing file is never overwritten.
- **Edge quirk:** the inclusive range means a degenerate tile is produced whenever W, or H, is an exact multiple of 512*s:
  - x = W, w = 0, xSize = 0, giving path `{W},{y},0,{h}/0,/0/default.jpg`. The same happens for y and H, and for the corner tile.
  - ImageMagick warns "geometry does not contain image", still exits 0, and writes a **1x1 JPEG**. Verified on IM 6.9.12.
  - Example: a 4096-wide image gets these junk tiles at every scale.
  - Decide whether to keep them. No IIIF client requests them.
- When `512*s` is at least both W and H, there is a single tile `0,0,W,H/ceil(W/s),/0`.

Each tile runs ImageMagick through MiniMagick 4.x. Each step is a separate process:
1. `Image.open(source)` copies the **original source file** (not the full JPEG) to `$TMPDIR/mini_magick*.{src ext}`, then runs `identify` to validate.
2. `mogrify -crop {w}x{h}+{x}+{y} -resize {xSize}x{ySize} <tmp>`. This rewrites the temp file **in the source format**, so a JPEG source goes through an extra lossy encode here.
3. `convert '<tmp>[0]' <tmp2>.jpg`. `@image.format "jpg"` keeps only the first frame and layer.
4. The file is copied byte-for-byte to the destination (`write` uses `FileUtils.copy_file`).

`-resize` fits the image into the box with aspect preserved: `scale = min(xSize/w, ySize/h)`, `out = max(1, floor(scale*dim + 0.5))`. For edge tiles the actual pixel size can differ from xSize/ySize by ±1 in rare cases. The path does not change.

- No `-quality`, `-strip`, `-colorspace`, `-interlace`, `-auto-orient` or `-sampling-factor` is passed. JPEG defaults:
  - The quality is the input JPEG's estimated quality. For non-JPEG input it is 92.
  - With quality ≥ 90, chroma subsampling is off (1x1). Otherwise the input sampling is kept.
  - The EXIF orientation tag is ignored. Metadata profiles are not stripped.
- Docker IM versions: `ruby:2.5` = Debian buster IM 6.9.10-23; `ruby:2.7` = bullseye IM 6.9.11-60. Resampling defaults to the Lanczos filter (Mitchell for palette/alpha images). Byte-identical JPEGs only come from the same IM version running the same steps. A native Go encoder can match paths and dimensions, but not bytes.
- **image_tile_override.rb** is the same as the gem's `resize`, with `+repage` appended: `mogrify -crop .. -resize .. +repage`. It only clears the virtual-canvas/page offset, which JPEG output doesn't store, so it has no pixel effect. It is **not required or prepended** in create_iiif_s3.rb (only ManifestOverride is), so it currently does nothing at all.

## 3. Variants

`generate_variants` returns a hash in this order: `full`, `thumbnail`, `reference`, `access`. Each variant does its own Image.open of the source, then the resize step, then `convert src[0] x.jpg`, then a copy.

| variant | mogrify | path |
|---|---|---|
| full | none | `full/full/0/default.jpg` |
| thumbnail | `-resize 250x250` | `full/{actualW},/0/default.jpg` |
| reference | `-resize 600x600` | `full/{actualW},/0/default.jpg` |
| access | `-resize 1200x1200` | `full/{actualW},/0/default.jpg` |

- Dimensions: `scale = min(S/W, S/H)`, `w = max(1, floor(W*scale+0.5))`, `h = max(1, floor(H*scale+0.5))`. Use float64 and divide before multiplying.
  - Verified: 4309x2702 gives 250x157, 600x376 and 1200x752.
  - **Small images are upscaled** because there is no `>` flag. Verified: 300x200 at 600 gives 600x400.
- `width`/`height` come from `identify` on the converted JPEG. The full variant is the source's page-0 dimensions, without EXIF rotation.
- `write ... unless File.exists?` means existing files are never overwritten, even with `force_image_generation`. Two variants that end up with the same width collide, and the earlier one in the order wins.
- `mime_type`: MiniMagick 4 returns `"image/" + format.downcase`, which is `"image/jpeg"`. `mini_magick` 5 removed it.

## 4. info.json

Old (gem) format. `file.puts JSON.pretty_generate(obj)` writes it, so it ends with a single `\n`:
```json
{
  "@context": "http://iiif.io/api/image/2/context.json",
  "@id": "<URI.escape(IMG(n))>",
  "protocol": "http://iiif.io/api/image",
  "width": W,
  "height": H,
  "sizes": [
    {"width": W, "height": H},          // full
    {"width": tw, "height": th},        // thumbnail
    {"width": rw, "height": rh},        // reference
    {"width": aw, "height": ah}         // access
  ],
  "profile": [
    "http://iiif.io/api/image/2/level0.json",
    {"supports": ["cors", "sizeByWhListed", "baseUriRedirect"]}
  ],
  "tiles": [{"width": 512, "scaleFactors": [1, 2, 4, 8]}]
}
```
The JSON above is compacted. The real file is pretty-printed, like incorrect_info.json. The key order is exactly as shown: `profile` is reassigned in place after `tiles` is added, so it keeps its position.

Target, corrected_info.json (the modifier's `transformInfoJSON`):
- keys in the order `@context, @id, profile, protocol, tiles, width, height`
- no `sizes`
- profile `[LEVEL_0, {"formats":["jpg"],"qualities":["default"],"supports":["cors","baseUriRedirect"]}]`, without `sizeByWhListed`
- tiles entry is `{"scaleFactors":[1,2,4,8],"width":512}`
- 2-space indent, each array element on its own line, one trailing `\n`
- `@id`, `width`, `height` and the tile values are unchanged from the old format

Go output must use `json.Encoder` with `SetEscapeHTML(false)` and `SetIndent("", "  ")`; Encoder adds the trailing `\n`. The modifier itself uses `MarshalIndent`, which escapes `<>&`. The `< something something >` placeholder in corrected_info.json therefore cannot be literal MarshalIndent output. Real ids can contain `&` after URI.escape, and those differ.

## 5. manifest.json, with ManifestOverride prepended

```
{
  "@context": "http://iiif.io/api/presentation/2/context.json",
  "@id": generate_id("I/manifest"),
  "@type": "sc:Manifest",
  "label": title || "",
  ["attribution"], ["logo"],                # never set by this caller
  "description": desc,                      # only if non-nil ("" IS emitted)
  ["license"], ["related"], ["metadata"],   # never set by this caller
  "thumbnail": {
    "@id": IMG(1)+"/full/{tw1},/0/default.jpg",
    "@type": "dctypes:Image",
    "width": tw1, "height": th1,
    "service": {"@context": "http://iiif.io/api/image/2/context.json", "@id": IMG(1), "profile": "http://iiif.io/api/image/2/level0.json"}
  },
  "viewingDirection": "left-to-right",
  "viewingHint": "individuals",
  "sequences": [ {
    "@id": generate_id("I/sequence/default"),
    "@type": "sc:Sequence",
    "canvases": [ CANVAS(n) for n in 1..N ]
  } ]
}
CANVAS(n) = {
  "@type": "sc:Canvas",
  "@id": generate_id("I/canvas/p{n}"),
  "label": "Page {n}",
  "width": Wn, "height": Hn,            # BOTH x2 if Wn < 1200 OR Hn < 1200
  "thumbnail": {
    "@id": IMG(n)+"/full/{twn},/0/default.jpg",
    "@type": "dctypes:Image",
    "width": twn,
    "height": th1,                      # BUG: primary's (page 1) thumbnail height
    "service": {"@context": IMAGE_CONTEXT, "@id": IMG(n), "profile": LEVEL_0}
  },
  "images": [ {
    "@type": "oa:Annotation",
    "@id": generate_id("I/annotation/p{n}"),
    "motivation": "sc:painting",
    "resource": {
      "@id": IMG(n)+"/full/full/0/default.jpg",
      "@type": "dcterms:Image",
      "format": "image/jpeg",
      "service": {"@context": IMAGE_CONTEXT, "@id": IMG(n), "profile": LEVEL_0},
      "width": Wn, "height": Hn        # real dims, never doubled
    },
    "on": <canvas @id>
  } ]
}
```
- Constants: `PRESENTATION_CONTEXT="http://iiif.io/api/presentation/2/context.json"`, `IMAGE_CONTEXT="http://iiif.io/api/image/2/context.json"`, `IMAGE_PROTOCOL="http://iiif.io/api/image"`, `LEVEL_0="http://iiif.io/api/image/2/level0.json"`, `sc:Sequence`, `sc:Canvas`, `oa:Annotation`, `dcterms:Image` (annotation resource), `dctypes:Image` (override thumbnails), `sc:painting`, `MIN_CANVAS_SIZE=1200`, `DEFAULT_VIEWING_DIRECTION="left-to-right"`, sequence name `default`, `sc:Manifest`, `sc:Collection`.
- Without the override, `thumbnail` would be a plain URI string in both the manifest and the canvases.
- No CSV `metadata` is passed through. Only `title` goes to `label` and `description` goes to `description`, and both come from page 1, the primary record.
- `save_all_files_to_disk` writes manifest.json first. It then writes each sub-object to its own file, adding `"@context": PRESENTATION_CONTEXT` **as the last key** if it is missing:
  - `sequence/default.json` = `{"@id","@type","canvases"[nested canvases without @context],"@context"}`
  - `canvas/p{n}.json` = `{"@type","@id","label","width","height","thumbnail","images"[annotation without @context],"@context"}`
  - `annotation/p{n}.json` = `{"@type","@id","motivation","resource","on","@context"}`
  - Each file is written before the next level down gets its `@context`, so nested objects never carry one.
- `collection/top.json` = `{"@context":PRESENTATION_CONTEXT,"@id":generate_id("collection/top"),"@type":"sc:Collection","label":"top","manifests":[{"@id":manifest @id,"@type":"sc:Manifest","label":label}]}`.
- Pretty-printing for every JSON file is Ruby `JSON.pretty_generate`, followed by `\n`:
  - 2-space indent, `": "` separator.
  - Arrays and objects are always multi-line.
  - Verified on json 2.3.0: strings are UTF-8 raw. Only `"`, `\` and control characters are escaped: `\b \f \n \r \t`, others as `\u00XX` with lowercase hex.
  - `/`, `<>&`, U+2028/2029 and DEL are **not** escaped. Go escapes U+2028/2029 even with SetEscapeHTML(false), and older Go writes `\u0008`/`\u000c`.
  - Ruby raises on invalid UTF-8.
  - Empty arrays print as `"[\n\n  ]"` and empty hashes as `"{\n  }"`, unlike Go's `[]`/`{}`. This can't happen in practice.

### Repeated `process_data` calls (one call per image)
The script appends a record, calls `load(@data)` with all records so far, then `process_data`, then deletes the source image. On call k:
- Records 1..k-1 already have `info.json`, so they go through `load_variants(info.json)`:
  - It builds only `full` and `thumbnail` as `FakeImageVariant`s, with `id = info["@id"]` (the **escaped** id) and mime `"image/jpeg"`.
  - The thumbnail size comes from `sizes.find{|s| s.width==250 || s.height==250}`. `full` comes first in that list, so a full image with a side of exactly 250 gets picked instead of the thumbnail.
- Record k gets its variants, tiles and info.json generated (info.json is written last).
- manifest, sequence, canvas/*, annotation/* and collection/top.json are all rewritten every call. The final state is the call-N output: records 1..N-1 use the "fake" variants and record N the real ones. That output is identical unless an id needed URI escaping.
- With the corrected info.json (no `sizes`), `load_variants` crashes on the 2nd image. Ticket 02 plans to cache thumbnail w/h in memory. A Go port should just keep the variant dimensions in memory and write the manifest once.

## 6. Quirks to decide on

1. The canvas thumbnail `height` uses `@primary` (page 1) thumbnail height. A portrait/landscape mix gives wrong heights.
2. The canvas is doubled when *either* side is under 1200, which doubles both sides. The annotation resource keeps the real dims.
3. Degenerate 0-width/0-height tiles appear when W or H is a multiple of 512*s. They are written as 1x1 JPEGs.
4. Variants upscale small images to 250/600/1200 (no `>` flag).
5. Only `info.json` @id is URI-escaped. Manifest image/service/thumbnail URIs aren't. JSON file paths come from escaped ids, while image paths are raw. On the skip path, escaped ids leak into the manifest.
6. `is_master` is ignored, and the primary is the image with page_number==1.
7. `collection/top.json` sits at the collection-level prefix and lists only the current job's single manifest. Each item job overwrites it in S3.
8. Existing JPEGs are never overwritten. A crash before info.json is written means a rerun regenerates the item but keeps any partial JPEGs.
9. JPEG sources are encoded lossily twice for resized variants and tiles (mogrify in place, then convert). The full variant is encoded only once. JPEG quality and chroma sampling are inherited from the source.
10. Each tile and each variant re-opens and copies the full source. This is slow, but has no effect on output.
11. The `load_variants` thumbnail lookup can pick the full entry when a full side is exactly 250.
12. `baseUriRedirect` is advertised, but with upload_to_s3=false no redirect objects are made, so the claim is false in both the old and the corrected profile.
13. `label` is `""` when the CSV has no match. `description` is omitted when nil but emitted when it is `""`. Leading spaces in CSV values are kept (the example CSV has them).
14. The image_tile_override (+repage) is not loaded. It would make no difference to the JPEGs anyway.
15. The script's "img_dir" creation is off by one segment (it never makes `tiles/`). Harmless.
