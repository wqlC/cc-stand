package dingtalkdws

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestGroupMembersPinnedPagination(t *testing.T) {
	for _, tc := range []struct {
		name, second string
		ok           bool
	}{
		{"complete", `{"success":true,"result":{"list":[{"openDingtalkId":"a"},{"openDingTalkId":"b","memberNick":"Bee"}],"hasMore":false}}`, true},
		{"loop", `{"success":true,"result":{"list":[],"hasMore":true,"nextCursor":"42"}}`, false},
		{"missing", `{"success":true,"result":{"list":[],"hasMore":true}}`, false},
		{"failed", `{"success":false,"result":{"list":[],"hasMore":false}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "dws")
			script := `#!/bin/sh
case "$*" in
 "chat group members --id cid --cursor 0 --format json --profile pinned")
 echo '{"success":true,"result":{"hasMore":true,"nextCursor":42,"list":[{"openDingtalkId":"a","memberEmpName":"Ada","memberGroupNick":"A","memberNick":"A"}]}}' ;;
 "chat group members --id cid --cursor 42 --format json --profile pinned")
 echo '` + tc.second + `' ;;
 *) exit 5 ;;
esac
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			a := New(map[string]any{"dws_bin": bin, "discover_profiles": false})
			got, err := a.GroupMembers(t.Context(), platformapi.Source{Type: "group", Target: "cid", Profile: "pinned"})
			want := []GroupMember{{ID: "a", Name: "Ada", Aliases: []string{"A"}}, {ID: "b", Name: "Bee"}}
			if tc.ok && (err != nil || !reflect.DeepEqual(got, want)) || !tc.ok && (err == nil || got != nil) {
				t.Fatalf("members=%v, error=%v", got, err)
			}
		})
	}
}
