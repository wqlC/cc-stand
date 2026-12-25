package dingtalkdws

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	platformapi "github.com/alibaba/cc-stand/platform"
)

// GroupMember contains the minimal directory data needed for CC rules.
type GroupMember struct {
	ID      string   `json:"id"`                // Stable Open ID for matching only.
	Name    string   `json:"name"`              // Employee name or nickname.
	Aliases []string `json:"aliases,omitempty"` // Other searchable display names.
}

var errGroupDirectory = errors.New("dingtalkdws: incomplete group directory")

// GroupMembers uses one pinned account for every page. Discard partial results
// if a command fails or a cursor loops, so an incomplete list never looks final.
func (a *Adapter) GroupMembers(ctx context.Context, source platformapi.Source) ([]GroupMember, error) {
	if source.Type != "group" || strings.TrimSpace(source.Target) == "" {
		return nil, errGroupDirectory
	}
	profile, err := a.MessageEventProfile(ctx, source.Profile)
	if err != nil {
		return nil, errGroupDirectory
	}
	worker := a.withProfile(profile)
	members := make([]GroupMember, 0)
	seen := map[string]bool{}
	cursors := map[string]bool{}
	cursor := "0"
	for len(cursors) < 1000 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if cursor == "" || cursors[cursor] {
			return nil, errGroupDirectory
		}
		cursors[cursor] = true
		out, err := worker.run(ctx, "chat", "group", "members", "--id", source.Target, "--cursor", cursor, "--format", "json")
		if err != nil {
			return nil, errGroupDirectory
		}
		var page struct {
			Success bool `json:"success"`
			Result  struct {
				List []struct {
					ID        string `json:"openDingtalkId"`
					Employee  string `json:"memberEmpName"`
					GroupNick string `json:"memberGroupNick"`
					Nick      string `json:"memberNick"`
				} `json:"list"`
				More   *bool           `json:"hasMore"`
				Next   json.RawMessage `json:"nextCursor"`
				Cursor json.RawMessage `json:"cursor"`
			} `json:"result"`
		}
		if json.Unmarshal(out, &page) != nil || !page.Success || page.Result.More == nil || page.Result.List == nil {
			return nil, errGroupDirectory
		}
		for _, row := range page.Result.List {
			id := strings.TrimSpace(row.ID)
			if id == "" {
				return nil, errGroupDirectory
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			member := GroupMember{ID: id}
			for _, v := range []string{row.Employee, row.GroupNick, row.Nick} {
				name := strings.TrimSpace(v)
				if name == "" || name == id || name == member.Name {
					continue
				}
				if member.Name == "" {
					member.Name = name
				} else if len(member.Aliases) == 0 || member.Aliases[0] != name {
					member.Aliases = append(member.Aliases, name)
				}
			}
			members = append(members, member)
		}
		if !*page.Result.More {
			return members, nil
		}
		next := page.Result.Next
		if len(next) == 0 {
			next = page.Result.Cursor
		}
		cursor = ""
		if json.Unmarshal(next, &cursor) != nil {
			var n json.Number
			if json.Unmarshal(next, &n) != nil {
				return nil, errGroupDirectory
			}
			cursor = n.String()
		}
		cursor = strings.TrimSpace(cursor)
	}
	return nil, errGroupDirectory
}
