package main

// SchemaVersion identifies the column set below. Bump it whenever a
// column is added, removed, renamed or reordered, or a column's meaning or
// format changes.
const SchemaVersion = 1

// Columns is the technical-metadata CSV schema, in output order. It is
// the column set of the hand-built glink technical_metadata.csv.
var Columns = []string{
	"file_name", "original_capture_file_name", "associated_object_identifier",
	"sequence_number", "object_title", "file_size_bytes", "md5_checksum",
	"s3_crc64nvme_checksum", "s3_uri", "file_format", "compression",
	"embedded_thumbnail", "pixel_width_px", "pixel_height_px", "megapixels",
	"orientation", "bits_per_sample", "total_bit_depth", "samples_per_pixel",
	"photometric_interpretation", "planar_configuration", "resolution_ppi",
	"physical_size_of_image_area_in", "icc_profile", "icc_profile_copyright_string",
	"exif_color_space", "photoshop_color_mode", "color_target_id",
	"target_aim_values", "device_type", "device_label_in_descriptive_metadata",
	"make", "model", "camera_head_sensor_unit", "body_camera_serial_number",
	"firmware", "sensor_type", "sensor_pixel_pitch_um", "native_sensor_resolution_px",
	"lens_model", "lens_serial_number", "lens_specification", "focal_length_mm",
	"reproduction_ratio", "exposure_time", "aperture", "iso", "exposure_program",
	"exposure_bias", "metering_mode", "light_source", "white_balance",
	"camera_image_number", "image_unique_id", "capture_software",
	"post_processing_software", "original_capture_dimensions_px",
	"capture_date_time", "last_modified_date_time", "photoshop_document_id",
	"capture_person", "capture_standard", "technical_notes",
}

// Record is the technical metadata of one file. Values holds the CSV
// columns (absent = blank); Extra holds fields that are recorded in JSONL
// only; Warnings are non-fatal findings.
type Record struct {
	Key      string            // canonical key: sort order and sharding
	Location string            // local path or s3:// URI actually read
	Values   map[string]string // column -> value
	Extra    map[string]string
	Warnings []string
}

func newRecord(key, location string) *Record {
	return &Record{Key: key, Location: location, Values: map[string]string{}, Extra: map[string]string{}}
}

func (r *Record) set(col, v string) { r.Values[col] = v }

func (r *Record) warn(msg string) { r.Warnings = append(r.Warnings, msg) }

// FileError is a file that could not be processed.
type FileError struct {
	Key      string `json:"key"`
	FileName string `json:"file_name"`
	Location string `json:"location"`
	Error    string `json:"error"`
}
