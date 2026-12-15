package main

import (
	"reflect"
	"testing"
)

func TestParseMembers(t *testing.T) {
	tests := []struct {
		name    string
		in      []string
		want    []string
		wantErr bool
	}{
		{"nil input gives empty non-nil slice", nil, []string{}, false},
		{"duplicates collapse and order is canonical", []string{"Dad", "Kiran", "Kiran"}, []string{"Kiran", "Dad"}, false},
		{"whitespace is trimmed", []string{" Vinay "}, []string{"Vinay"}, false},
		{"unknown member rejected", []string{"Bob"}, nil, true},
		{"wrong casing rejected", []string{"kiran"}, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, errMsg := parseMembers(tc.in)
			if (errMsg != "") != tc.wantErr {
				t.Fatalf("errMsg = %q, wantErr %v", errMsg, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if got == nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDiffNoteFieldsMembers(t *testing.T) {
	base := noteFields{Members: []string{}}

	changed := base
	changed.Members = []string{"Kiran", "Dad"}
	if got, want := diffNoteFields(base, changed, false), "members: none → Kiran, Dad"; got != want {
		t.Fatalf("diff = %q, want %q", got, want)
	}

	if got := diffNoteFields(base, noteFields{Members: []string{}}, false); got != "" {
		t.Fatalf("identical members should produce no diff, got %q", got)
	}
}
