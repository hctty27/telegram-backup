package storage

import "testing"

func TestParseUploadEngine(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want UploadEngine
	}{
		{"", UploadEngineNative},
		{"native", UploadEngineNative},
		{" NATIVE ", UploadEngineNative},
		{"rclone", UploadEngineRclone},
		{" RCLONE ", UploadEngineRclone},
	} {
		got, err := ParseUploadEngine(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("ParseUploadEngine(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"auto", "legacy", "1", "0", "true"} {
		if _, err := ParseUploadEngine(raw); err == nil {
			t.Errorf("ParseUploadEngine(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestValidateRcloneIntent(t *testing.T) {
	tests := []struct {
		name     string
		intentID string
		matches  []driveObject
		wantErr  bool
	}{
		{name: "new destination is allowed"},
		{name: "existing legacy destination is allowed", matches: []driveObject{{ID: "legacy-id"}}},
		{name: "matching native object is allowed", intentID: "native-id", matches: []driveObject{{ID: "native-id"}}},
		{name: "reserved native ID must not be replaced", intentID: "native-id", wantErr: true},
		{name: "mismatched native object is rejected", intentID: "native-id", matches: []driveObject{{ID: "other-id"}}, wantErr: true},
		{name: "ambiguous destination is rejected", matches: []driveObject{{ID: "one"}, {ID: "two"}}, wantErr: true},
		{name: "invalid provider ID is rejected", matches: []driveObject{{ID: "../unsafe"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRcloneIntent(tc.intentID, "file", tc.matches)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateRcloneIntent() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestRcloneFolderNeedsCreate(t *testing.T) {
	tests := []struct {
		name     string
		intentID string
		matches  []driveObject
		want     bool
		wantErr  bool
	}{
		{name: "new folder is created even when unrelated native file intents exist", want: true},
		{name: "existing legacy folder is reused", matches: []driveObject{{ID: "legacy-folder"}}},
		{name: "matching native folder is reused", intentID: "native-folder", matches: []driveObject{{ID: "native-folder"}}},
		{name: "reserved but missing native folder is not replaced", intentID: "native-folder", wantErr: true},
		{name: "conflicting folder identity is rejected", intentID: "native-folder", matches: []driveObject{{ID: "other-folder"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rcloneFolderNeedsCreate(tc.intentID, tc.matches)
			if (err != nil) != tc.wantErr {
				t.Fatalf("rcloneFolderNeedsCreate() error = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("rcloneFolderNeedsCreate() = %v, want %v", got, tc.want)
			}
		})
	}
}
