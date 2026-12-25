package bridge

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const missionObservationLimit = 200

// MissionSample is one trigger in a single, ordered conversation CC.
type MissionSample struct {
	ID        string `json:"id"`
	OpenID    string `json:"open_id,omitempty"`
	Text      string `json:"text"`
	QuoteID   string `json:"quote_id,omitempty"`
	QuoteText string `json:"quote_text,omitempty"`
	AtMS      int64  `json:"at_ms,omitempty"`
	itemID    string
	owner     string // private task takeover generation, never shown to a model
	anchor    string
	ambiguous bool
}

type MissionSuggestion struct {
	MessageID string `json:"message_id"`
	ItemID    string `json:"item_id,omitempty"`
	AtMS      int64  `json:"at_ms,omitempty"`
	Action    string `json:"action"`
	Group     string `json:"group,omitempty"`
	Reason    string `json:"reason"`
}

type MissionObservation struct {
	Suggestions []MissionSuggestion `json:"suggestions"`
	Truncated   bool                `json:"truncated"`
}

var (
	observerEntity = regexp.MustCompile(`(?i)(计划|工单|订单|\bissue|\bpr|\btrace)[ ]*(id)?[：:# ]*([0-9a-z_-]*[0-9][0-9a-z_-]*)`)
	observerNumber = regexp.MustCompile(`[0-9]{4,}`)
	observerTopic  = regexp.MustCompile(`曝光|消耗|召回|白屏|报错|超时|延迟|失败率`)
	observerNoise  = regexp.MustCompile(`^(收到|谢谢|好的|辛苦了|ok)[。！! ]*$`)
)

type observationClues struct {
	entity, topic string
	multiple      bool
}

func sampleClues(text string) (c observationClues) {
	add := func(field *string, value string) {
		if *field != "" && *field != value {
			c.multiple = true
		}
		*field = value
	}
	// Explicitly typed identifiers keep their namespace. Bare numbers are
	// only a conflict signal or a tentative group, never an attachment key.
	for _, match := range observerEntity.FindAllStringSubmatch(strings.ToLower(text), -1) {
		add(&c.entity, match[1]+":"+match[3])
	}
	for _, number := range observerNumber.FindAllString(observerEntity.ReplaceAllString(text, " "), -1) {
		if !strings.HasSuffix(c.entity, ":"+number) {
			add(&c.entity, number)
		}
	}
	for _, topic := range observerTopic.FindAllString(text, -1) {
		add(&c.topic, topic)
	}
	return c
}

func (c observationClues) conflicts(other observationClues) bool {
	return c.entity != "" && other.entity != "" && c.entity != other.entity &&
		!strings.HasSuffix(c.entity, ":"+other.entity) && !strings.HasSuffix(other.entity, ":"+c.entity) ||
		c.topic != "" && other.topic != "" && c.topic != other.topic
}

// ObserveMissions is a pure replay. Suggestions never become executable commands.
func ObserveMissions(samples []MissionSample) (MissionObservation, error) {
	var out MissionObservation
	if len(samples) > missionObservationLimit {
		return out, errors.New("每次最多观察 200 条消息")
	}
	type evidence struct {
		clues observationClues
		group string
		text  string
	}
	out.Suggestions = make([]MissionSuggestion, 0, len(samples))
	seen := make(map[string]evidence)
	objects := make(map[string]bool)
	for i, sample := range samples {
		_, duplicate := seen[sample.ID]
		_, aliasUsed := seen[sample.OpenID]
		if strings.TrimSpace(sample.ID) == "" || duplicate || aliasUsed || sample.OpenID != "" && strings.TrimSpace(sample.OpenID) == "" {
			return MissionObservation{}, fmt.Errorf("第 %d 条消息缺少 ID 或标识冲突", i+1)
		}
		clues := sampleClues(sample.Text)
		row := MissionSuggestion{MessageID: sample.ID, ItemID: sample.itemID, AtMS: sample.AtMS, Action: "review"}
		parent, found := seen[sample.QuoteID]
		switch {
		case sample.ambiguous || clues.multiple:
			row.Reason = "存在多个对象、问题或事项"
		case sample.anchor != "":
			row.Action, row.Group, row.Reason = "known", sample.anchor, "已有事项的来源轮次"
		case observerNoise.MatchString(strings.ToLower(strings.TrimSpace(sample.Text))):
			row.Action, row.Reason = "ignore", "简短确认"
		case sample.QuoteID != "":
			switch {
			case !found || parent.group == "":
				row.Reason = "引用在窗口外或尚未归组"
			case sample.QuoteText != "" && !strings.Contains(parent.text, sample.QuoteText):
				row.Reason = "引用摘要与原文不一致"
			case clues.conflicts(parent.clues):
				row.Reason = "与引用任务的对象或问题冲突"
			default:
				row.Action, row.Group, row.Reason = "attach", parent.group, "引用链命中同组输入"
				if clues.entity == "" || strings.HasSuffix(parent.clues.entity, ":"+clues.entity) {
					clues.entity = parent.clues.entity
				}
				if clues.topic == "" {
					clues.topic = parent.clues.topic
				}
			}
		case clues.entity != "" && clues.topic != "" && !objects[observerID(clues.entity)]:
			row.Action, row.Group, row.Reason = "new", fmt.Sprintf("G%03d", i+1), "首次出现明确对象和问题"
		case objects[observerID(clues.entity)]:
			row.Reason = "对象重复，缺少可验证引用"
		default:
			row.Reason = "证据不足"
		}
		if row.Group != "" && clues.entity != "" {
			objects[observerID(clues.entity)] = true
		}
		entry := evidence{clues, row.Group, sample.Text}
		seen[sample.ID] = entry
		if sample.OpenID != "" {
			seen[sample.OpenID] = entry
		}
		out.Suggestions = append(out.Suggestions, row)
	}
	return out, nil
}

func observerID(entity string) string {
	if _, id, ok := strings.Cut(entity, ":"); ok {
		return id
	}
	return entity
}
