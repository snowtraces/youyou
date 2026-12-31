package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/types"
)

type fakeMemoryProvider struct {
	mu            sync.Mutex
	extract       string
	relation      string
	summaryFail   bool
	extractCalls  int
	relationCalls int
	summaryCalls  int
}

func (f *fakeMemoryProvider) Chat(ctx context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	system := ""
	if len(req.Messages) > 0 {
		system = req.Messages[0].Content
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.Contains(system, "记忆抽取器"):
		f.extractCalls++
		return &model.ChatResponse{Content: f.extract}, nil
	case strings.Contains(system, "记忆归并判断器"):
		f.relationCalls++
		return &model.ChatResponse{Content: f.relation}, nil
	case strings.Contains(system, "记忆摘要提炼器"):
		f.summaryCalls++
		if f.summaryFail {
			return &model.ChatResponse{Content: `{"topics":[]}`}, nil
		}
		return &model.ChatResponse{Content: fakeSummary(req.Messages[len(req.Messages)-1].Content)}, nil
	default:
		return nil, errors.New("unexpected model request")
	}
}

func (f *fakeMemoryProvider) Stream(context.Context, model.ChatRequest) (<-chan model.ChatChunk, error) {
	return nil, errors.New("stream not supported in test")
}

func clipRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

func fakeSummary(userContent string) string {
	start := strings.Index(userContent, "{")
	if start < 0 {
		return `{"topics":[],"root":{}}`
	}
	var in summaryInput
	if err := json.Unmarshal([]byte(userContent[start:]), &in); err != nil {
		return `{"topics":[],"root":{}}`
	}
	out := summaryOutput{}
	titles := make([]string, 0, len(in.Topics))
	topicKeys := make([]string, 0, len(in.Topics))
	for _, topic := range in.Topics {
		factTitles := make([]string, 0, len(topic.Facts))
		ids := make([]string, 0, len(topic.Facts))
		for _, fact := range topic.Facts {
			factTitles = append(factTitles, fact.Title)
			ids = append(ids, fact.ID)
		}
		item := struct {
			TopicKey string   `json:"topic_key"`
			Summary  string   `json:"summary"`
			FactIDs  []string `json:"fact_ids"`
		}{TopicKey: topic.TopicKey, FactIDs: ids}
		item.Summary = clipRunes("主题摘要["+topic.Title+"]："+strings.Join(factTitles, "、"), 280)
		out.Topics = append(out.Topics, item)
		titles = append(titles, topic.Title)
		topicKeys = append(topicKeys, topic.TopicKey)
	}
	limit := 340
	if in.ScopeType == "user" {
		limit = 220
	}
	out.Root.Summary = clipRunes("画像摘要："+strings.Join(titles, "、"), limit)
	out.Root.TopicKeys = topicKeys
	raw, _ := json.Marshal(out)
	return string(raw)
}

type fakeModelService struct {
	provider model.Provider
	cfg      *types.ModelConfig
}

func (f *fakeModelService) DefaultModel() (*types.ModelConfig, error) {
	if f.cfg == nil {
		return nil, errors.New("no model configured")
	}
	return f.cfg, nil
}

func (f *fakeModelService) Provider(*types.ModelConfig) (model.Provider, error) {
	return f.provider, nil
}

type autoFixture struct {
	store     *storage.Store
	svc       *Service
	consol    *Consolidator
	provider  *fakeMemoryProvider
	workspace string
	project   string
}

func newAutoFixture(t *testing.T) *autoFixture {
	t.Helper()
	root := t.TempDir()
	store, err := storage.Open(filepath.Join(root, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := NewService(store, event.NewBus())
	project := "proj-a"
	workspace := filepath.Join(root, "default-workspace")
	svc.ConfigureScopes(project, root)
	provider := &fakeMemoryProvider{extract: `{"candidates":[]}`, relation: `{"relations":[]}`}
	models := &fakeModelService{provider: provider, cfg: &types.ModelConfig{ID: "test", Model: "fake", MaxTokens: 512}}
	consol := NewConsolidator(store, svc, models, nil, func() bool { return true })
	consol.cfg.IdleDelay = 0
	consol.cfg.SummaryDelay = 0
	consol.cfg.PollInterval = 10 * time.Millisecond
	consol.cfg.Timeout = 5 * time.Second
	return &autoFixture{store: store, svc: svc, consol: consol, provider: provider, workspace: workspace, project: project}
}

type turn struct {
	conversationID string
	userMessageID  string
	assistantID    string
	taskID         string
}

func (f *autoFixture) appendTurn(t *testing.T, conversationID, userContent, assistantContent string) turn {
	t.Helper()
	now := types.NowMS()
	if conversationID == "" {
		conversationID = types.NewID("conv")
		if err := f.store.CreateConversation(&types.Conversation{
			ID: conversationID, Title: "test", Workspace: f.workspace, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	userMsg := &types.Message{ID: types.NewID("msg"), ConversationID: conversationID, Role: "user", Content: userContent, CreatedAt: now}
	if err := f.store.CreateMessage(userMsg); err != nil {
		t.Fatal(err)
	}
	task := &types.Task{
		ID: types.NewID("task"), ConversationID: conversationID, Title: "chat", Description: userContent,
		Status: types.TaskCompleted, Source: "chat", TaskType: "chat", Workspace: f.workspace,
		CreatedAt: now, UpdatedAt: now, CompletedAt: now,
	}
	if err := f.store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	assistant := &types.Message{
		ID: types.NewID("msg"), ConversationID: conversationID, Role: "assistant", Content: assistantContent,
		TaskID: task.ID, CreatedAt: now + 1,
	}
	if err := f.store.CreateMessage(assistant); err != nil {
		t.Fatal(err)
	}
	if err := f.consol.QueueTask(task); err != nil {
		t.Fatal(err)
	}
	return turn{conversationID: conversationID, userMessageID: userMsg.ID, assistantID: assistant.ID, taskID: task.ID}
}

func candidateJSON(t *testing.T, candidate map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"candidates": []any{candidate}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func userCandidate(turn turn, memoryType, topicKey, title, content, subjectKey string, importance int) map[string]any {
	return map[string]any{
		"memory_type": memoryType, "topic_key": topicKey, "title": title, "content": content,
		"importance": importance, "durability": "long_term", "basis": "explicit_user_statement",
		"confidence": "high", "subject_key": subjectKey,
		"evidence": []any{map[string]any{
			"message_id": turn.userMessageID, "task_id": "", "quote": content,
		}},
	}
}

func TestAutoConsolidatesPreferenceIntoHierarchy(t *testing.T) {
	f := newAutoFixture(t)
	preference := "以后回答先给结论，再列依据"
	turn := f.appendTurn(t, "", preference, "好的，之后我会先给结论。")
	f.provider.extract = candidateJSON(t, userCandidate(turn, "user", "user.communication", "回答结构偏好", preference, "communication.answer_style", 4))
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	items, err := f.svc.Search(types.MemoryFilter{Query: "回答", Status: "active"})
	if err != nil || len(items) != 1 {
		t.Fatalf("auto fact = %+v err=%v", items, err)
	}
	fact := items[0]
	if fact.TopicKey != "user.communication" || fact.SourceType != "auto_extract" || fact.Importance != 4 || fact.MemoryType != types.MemoryUser {
		t.Fatalf("unexpected auto fact: %+v", fact)
	}
	forest, err := f.svc.Forest()
	if err != nil || len(forest.Trees) != 1 {
		t.Fatalf("forest = %+v err=%v", forest, err)
	}
	tree := forest.Trees[0]
	if tree.ScopeType != "user" || tree.Root.Dirty || tree.Root.Summary == "" || len(tree.Topics) != 1 {
		t.Fatalf("user tree not consolidated: %+v", tree)
	}
	topic := tree.Topics[0]
	if topic.Node.Dirty || topic.Node.Summary == "" || len(topic.Facts) != 1 {
		t.Fatalf("topic card = %+v", topic)
	}
	prompt := f.svc.BuildPromptContext("回答应该先给什么", f.project, 1200)
	if !strings.Contains(prompt, tree.Root.Summary) || !strings.Contains(prompt, topic.Node.Summary) {
		t.Fatalf("prompt missing L3/L2 summaries: %s", prompt)
	}
	if strings.Contains(prompt, preference) {
		t.Fatalf("default prompt should not contain atomic fact text verbatim: %s", prompt)
	}
	detail, err := f.svc.ReadNodeForWorkspace(topic.Node.ID, f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	facts, _ := detail["facts"].([]types.Memory)
	if len(facts) != 1 || facts[0].Content != preference {
		t.Fatalf("memory.read detail = %+v", detail)
	}
}

func TestProjectScopeDedupeAndCorrection(t *testing.T) {
	f := newAutoFixture(t)
	oldText := "项目 A 使用 SQLite，不引入向量库"
	first := f.appendTurn(t, "", oldText, "已了解。")
	f.provider.extract = candidateJSON(t, userCandidate(first, "project", "project.stack", "项目存储选型", oldText, "project.storage", 4))
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, _ := f.svc.Search(types.MemoryFilter{ScopeID: f.project, Status: "active", MemoryType: types.MemoryProject})
	if len(items) != 1 {
		t.Fatalf("project fact = %+v", items)
	}
	originalID := items[0].ID
	summaryCount := f.provider.summaryCalls
	promptA := f.svc.BuildPromptContext("这个项目用 SQLite 还是向量库", f.project, 1200)
	promptB := f.svc.BuildPromptContext("这个项目用 SQLite 还是向量库", "proj-b", 1200)
	if !strings.Contains(promptA, "主题摘要[技术栈与架构]") {
		t.Fatalf("project A prompt missing relevant topic: %s", promptA)
	}
	if strings.Contains(promptB, "主题摘要[技术栈与架构]") || strings.Contains(promptB, "画像摘要：技术栈与架构") {
		t.Fatalf("project A memory leaked into project B: %s", promptB)
	}

	// Repeating the same fact coalesces to a duplicate, adds evidence, and
	// does not trigger another summary roll-up.
	second := f.appendTurn(t, first.conversationID, oldText, "好的，已确认。")
	f.provider.extract = candidateJSON(t, userCandidate(second, "project", "project.stack", "项目存储选型", oldText, "project.storage", 4))
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, _ = f.svc.Search(types.MemoryFilter{ScopeID: f.project, Status: "active", MemoryType: types.MemoryProject})
	if len(items) != 1 || items[0].ID != originalID {
		t.Fatalf("duplicate created a second fact: %+v", items)
	}
	sources, _ := f.store.ListMemorySources(originalID)
	if len(sources) < 2 {
		t.Fatalf("duplicate should attach new evidence source: %+v", sources)
	}
	if f.provider.summaryCalls != summaryCount {
		t.Fatalf("duplicate triggered summary rebuild: calls %d -> %d", summaryCount, f.provider.summaryCalls)
	}

	// Explicit correction updates the same fact in place and keeps the old
	// value only in the revision log.
	correction := "项目 A 改用 PostgreSQL，不再使用 MySQL"
	third := f.appendTurn(t, first.conversationID, correction, "已改为 PostgreSQL。")
	f.provider.extract = candidateJSON(t, userCandidate(third, "project", "project.stack", "项目存储选型", correction, "project.storage", 4))
	f.provider.relation = fmt.Sprintf(`{"relations":[{"index":0,"relation":"update","target_id":%q}]}`, originalID)
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, _ = f.svc.Search(types.MemoryFilter{ScopeID: f.project, Status: "active", MemoryType: types.MemoryProject})
	if len(items) != 1 || items[0].ID != originalID || items[0].Content != correction {
		t.Fatalf("correction did not update in place: %+v", items)
	}
	revisions, _ := f.store.ListMemoryRevisions(originalID)
	if len(revisions) == 0 || revisions[0].OldContent != oldText {
		t.Fatalf("old revision missing: %+v", revisions)
	}
	forest, _ := f.svc.Forest()
	for _, tree := range forest.Trees {
		if tree.ScopeType == "project" && tree.ScopeID == f.project {
			if tree.Root.Dirty || tree.Topics[0].Node.Dirty {
				t.Fatalf("corrected tree should be clean after re-summary: %+v", tree)
			}
		}
	}
}

func TestDropsSensitiveInferenceEphemeralAndWeakCandidates(t *testing.T) {
	f := newAutoFixture(t)
	secret := "sk-abcdefghijklmnopqrstuvwxyz123456"
	content := "我的配置里有一个密钥，以后可能用英文回答"
	turn := f.appendTurn(t, "", content, "明白了。")
	base := userCandidate(turn, "user", "user.communication", "安全设置", "用户的密钥是 "+secret, "secret.key", 5)
	sensitive := map[string]any{
		"memory_type": "user", "topic_key": "user.communication", "title": "安全设置", "content": "用户的密钥是 " + secret,
		"importance": 5, "durability": "long_term", "basis": "explicit_user_statement", "confidence": "high",
		"subject_key": "secret.key", "evidence": []any{map[string]any{"message_id": turn.userMessageID, "task_id": "", "quote": "我的配置里有一个密钥"}},
	}
	inference := map[string]any{
		"memory_type": "user", "topic_key": "user.communication", "title": "语言推断", "content": "用户可能喜欢英文回答",
		"importance": 5, "durability": "long_term", "basis": "assistant_inference", "confidence": "high",
		"subject_key": "language", "evidence": []any{map[string]any{"message_id": turn.assistantID, "task_id": "", "quote": "明白了。"}},
	}
	ephemeral := userCandidate(turn, "user", "user.other", "临时提醒", "今天下午三点提醒我开会", "reminder", 4)
	ephemeral["durability"] = "ephemeral"
	medium := userCandidate(turn, "user", "user.communication", "可能语言偏好", "以后可能用英文回答", "language", 4)
	medium["confidence"] = "medium"
	_ = base
	raw, _ := json.Marshal(map[string]any{"candidates": []any{sensitive, inference, ephemeral, medium}})
	f.provider.extract = string(raw)
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, _ := f.svc.Search(types.MemoryFilter{Status: "all"})
	if len(items) != 0 {
		t.Fatalf("dropped candidates must not create facts: %+v", items)
	}
	audits, err := f.store.ListMemoryCandidates(20)
	if err != nil || len(audits) != 4 {
		t.Fatalf("decision audits = %+v err=%v", audits, err)
	}
	rules := map[string]string{}
	for _, audit := range audits {
		rules[audit.Title] = audit.DecisionRule
		if strings.Contains(audit.Content+audit.Title+audit.EvidenceJSON, secret) {
			t.Fatalf("sensitive content persisted in audit: %+v", audit)
		}
	}
	if rules["敏感内容已省略"] != "sensitive" || rules["语言推断"] != "assistant_inference" {
		t.Fatalf("unexpected decision rules: %+v", rules)
	}
	if rules["临时提醒"] != "ephemeral" || rules["可能语言偏好"] != "low_confidence" {
		t.Fatalf("unexpected decision rules: %+v", rules)
	}
}

func TestSummaryFailureKeepsDirtyAndDeletionInvalidatesImmediately(t *testing.T) {
	f := newAutoFixture(t)
	pref := "我的偏好是用中文简洁回答"
	turn := f.appendTurn(t, "", pref, "好的。")
	f.provider.extract = candidateJSON(t, userCandidate(turn, "user", "user.communication", "回答语言偏好", pref, "communication.language", 4))
	f.provider.summaryFail = true
	if err := f.consol.RunOnce(context.Background()); err == nil {
		t.Fatal("expected summary validation error")
	}
	items, _ := f.svc.Search(types.MemoryFilter{Query: "回答", Status: "active"})
	if len(items) != 1 {
		t.Fatalf("fact should be saved even when summary fails: %+v", items)
	}
	fact := items[0]
	forest, _ := f.svc.Forest()
	if len(forest.Trees) != 1 || !forest.Trees[0].Root.Dirty || forest.Trees[0].Root.Summary != "" {
		t.Fatalf("failed summary should leave root dirty and empty: %+v", forest.Trees)
	}
	if len(forest.Trees[0].Topics) != 1 || !forest.Trees[0].Topics[0].Node.Dirty {
		t.Fatalf("failed summary should leave topic dirty: %+v", forest.Trees[0].Topics)
	}
	// memory.read still exposes the active leaf facts while summaries are dirty.
	detail, err := f.svc.ReadNodeForWorkspace(forest.Trees[0].Topics[0].Node.ID, f.workspace)
	if err != nil || len(detail["facts"].([]types.Memory)) != 1 {
		t.Fatalf("detail fallback = %+v err=%v", detail, err)
	}

	f.provider.summaryFail = false
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	if forest.Trees[0].Root.Dirty || forest.Trees[0].Root.Summary == "" || forest.Trees[0].Topics[0].Node.Dirty {
		t.Fatalf("summary should recover on retry: %+v", forest.Trees[0])
	}

	if err := f.svc.Delete(fact.ID); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	if !forest.Trees[0].Root.Dirty || forest.Trees[0].Root.Summary != "" {
		t.Fatalf("deleting a fact must invalidate root summary immediately: %+v", forest.Trees[0].Root)
	}
	for _, topic := range forest.Trees[0].Topics {
		if topic.Node.Summary != "" {
			t.Fatalf("deleted fact left summary text behind: %+v", topic.Node)
		}
	}
	if prompt := f.svc.BuildPromptContext("回答语言", f.project, 1200); strings.Contains(prompt, pref) {
		t.Fatalf("deleted fact still injected: %s", prompt)
	}
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	if forest.Trees[0].Root.Dirty {
		t.Fatalf("empty scope should be cleaned after consolidation: %+v", forest.Trees[0].Root)
	}
}

func TestLockArchiveAndRebuildSummaryNodes(t *testing.T) {
	f := newAutoFixture(t)
	pref := "以后回答先给结论，再列依据"
	turn := f.appendTurn(t, "", pref, "好的。")
	f.provider.extract = candidateJSON(t, userCandidate(turn, "user", "user.communication", "回答结构偏好", pref, "communication.answer_style", 4))
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ := f.svc.Forest()
	tree := forest.Trees[0]
	rootID := tree.Root.ID
	topicID := tree.Topics[0].Node.ID
	oldRootSummary := tree.Root.Summary

	// Pin the profile card: new facts still update topic cards, but the pinned
	// root text is preserved.
	if _, err := f.svc.UpdateNodeState(rootID, "active", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(types.MemoryInput{
		MemoryType: types.MemoryUser, TopicKey: "user.workflow", Title: "工作方式偏好", Content: "我习惯先看要点再看细节",
		SourceType: "manual", Importance: 4,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	tree = forest.Trees[0]
	if tree.Root.Summary != oldRootSummary || !tree.Root.Pinned || tree.Root.Dirty {
		t.Fatalf("pinned root was overwritten or left dirty: %+v", tree.Root)
	}
	workflowFound := false
	for _, topic := range tree.Topics {
		if topic.Node.TopicKey == "user.workflow" && !topic.Node.Dirty && topic.Node.Summary != "" {
			workflowFound = true
		}
	}
	if !workflowFound {
		t.Fatalf("new fact topic was not consolidated: %+v", tree.Topics)
	}

	// Unpin and rebuild: the root now includes both topics.
	if _, err := f.svc.UpdateNodeState(rootID, "active", false); err != nil {
		t.Fatal(err)
	}
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	tree = forest.Trees[0]
	if tree.Root.Pinned || tree.Root.Summary == "" || tree.Root.Summary == oldRootSummary {
		t.Fatalf("unpinned root did not rebuild: %+v", tree.Root)
	}

	// Archive one topic: it stops being injected and is removed from the
	// rebuilt root profile.
	communicationID := ""
	for _, topic := range tree.Topics {
		if topic.Node.TopicKey == "user.communication" {
			communicationID = topic.Node.ID
		}
	}
	if communicationID == "" {
		communicationID = topicID
	}
	if _, err := f.svc.UpdateNodeState(communicationID, "archived", false); err != nil {
		t.Fatal(err)
	}
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	prompt := f.svc.BuildPromptContext("回答结构", f.project, 1200)
	if strings.Contains(prompt, "沟通偏好") {
		t.Fatalf("archived topic still injected: %s", prompt)
	}

	if err := f.svc.RebuildNode(rootID); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	for _, item := range forest.Trees {
		if item.Root.ID == rootID && (!item.Root.Dirty || item.Root.Summary != "") {
			t.Fatalf("manual rebuild should invalidate immediately: %+v", item.Root)
		}
	}
	if err := f.consol.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	forest, _ = f.svc.Forest()
	for _, item := range forest.Trees {
		if item.Root.ID == rootID && (item.Root.Dirty || item.Root.Summary == "") {
			t.Fatalf("manual rebuild did not complete: %+v", item.Root)
		}
	}
}
