package dingtalkdws

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	platformapi "github.com/alibaba/cc-stand/platform"
)

func TestGroupBots(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		want           []GroupMember
	}{
		{"pinned", `{"success":true,"result":{"bots":[{"botOpenDingTalkId":" bot ","openBotId":"other","robotCode":"code","name":" Alarm "},{"botOpenDingTalkId":"bot"}]}}`, []GroupMember{{ID: "bot", Name: "Alarm"}}},
		{"empty", `{"success":true,"result":{"bots":[]}}`, []GroupMember{}},
		{"missing identity", `{"success":true,"result":{"bots":[{"openBotId":"other","robotCode":"code"}]}}`, nil},
		{"missing list", `{"success":true,"result":{}}`, nil},
		{"failed", `{"success":false,"result":{"bots":[]}}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "dws")
			script := `#!/bin/sh
[ "$*" = "chat group bots --group cid --format json --profile pinned" ] || exit 5
echo '` + tc.response + `'
`
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			a := New(map[string]any{"dws_bin": bin, "discover_profiles": false})
			got, err := a.GroupBots(t.Context(), platformapi.Source{Type: "group", Target: "cid", Profile: "pinned"})
			if (err != nil) != (tc.want == nil) || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("bots=%v, error=%v", got, err)
			}
		})
	}
}
