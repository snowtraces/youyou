// Package memory manages long-term, traceable user/project memory on top of
// SQLite and FTS5. Memory is never injected without a source and timestamps.
//
// V1 proactive consolidation stores atomic facts (memories) as leaves of a
// hierarchical tree. Topic cards and per-scope profile cards are derived
// summaries stored in memory_nodes; they are rebuilt asynchronously by the
// Consolidator when their facts change.
package memory

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type Service struct {
	store *storage.Store
	bus   *event.Bus

	scopeMu       sync.RWMutex
	projectID     string
	workspaceRoot string
}

func NewService(store *storage.Store, bus *event.Bus) *Service {
	s := &Service{store: store, bus: bus}
	_ = s.BackfillTree()
	return s
}

// ConfigureScopes wires the same project-scope rule as the planner: workspaces
// inside the managed root belong to the configured project id (root basename),
// otherwise the selected folder basename becomes the project scope.
func (s *Service) ConfigureScopes(projectID, workspaceRoot string) {
	s.scopeMu.Lock()
	s.projectID = strings.TrimSpace(projectID)
	s.workspaceRoot = strings.TrimSpace(workspaceRoot)
	s.scopeMu.Unlock()
}

func (s *Service) ProjectScopeForWorkspace(workspace string) string {
	s.scopeMu.RLock()
	projectID, root := s.projectID, s.workspaceRoot
	s.scopeMu.RUnlock()
	if strings.TrimSpace(workspace) == "" {
		return projectID
	}
	cleaned := filepath.Clean(workspace)
	if root != "" && pathWithin(root, cleaned) {
		return projectID
	}
	base := filepath.Base(cleaned)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return projectID
	}
	return base
}

func pathWithin(root, path string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ---- Topic taxonomy ------------------------------------------------------

type TopicDef struct {
	Key   string
	Title string
}

var userTopics = []TopicDef{
	{Key: "user.communication", Title: "沟通偏好"},
	{Key: "user.workflow", Title: "工作方式"},
	{Key: "user.identity", Title: "身份背景"},
	{Key: "user.tech", Title: "技术偏好"},
	{Key: "user.other", Title: "其他用户信息"},
}

var projectTopics = []TopicDef{
	{Key: "project.overview", Title: "项目概览"},
	{Key: "project.stack", Title: "技术栈与架构"},
	{Key: "project.constraints", Title: "约束与规范"},
	{Key: "project.decisions", Title: "决策记录"},
	{Key: "project.workflow", Title: "协作约定"},
	{Key: "project.experience", Title: "经验教训"},
	{Key: "project.other", Title: "其他项目信息"},
}

var topicTitles = func() map[string]string {
	m := map[string]string{}
	for _, def := range append(append([]TopicDef{}, userTopics...), projectTopics...) {
		m[def.Key] = def.Title
	}
	return m
}()

func TopicDefinitions(scopeType string) []TopicDef {
	if scopeType == "user" {
		return append([]TopicDef{}, userTopics...)
	}
	return append([]TopicDef{}, projectTopics...)
}

func TopicTitle(key string) string {
	if title, ok := topicTitles[key]; ok {
		return title
	}
	return "其他记忆"
}

func defaultTopic(memoryType types.MemoryType) string {
	switch memoryType {
	case types.MemoryUser:
		return "user.other"
	case types.MemoryProject:
		return "project.other"
	case types.MemoryExperience:
		return "project.experience"
	default:
		return ""
	}
}

// NormalizeTopic maps a model/manual topic to the controlled taxonomy.
// ok=false means the key explicitly belongs to another scope and must be
// discarded (auto extraction) rather than silently moved.
func NormalizeTopic(memoryType types.MemoryType, topicKey string) (string, bool) {
	topicKey = strings.TrimSpace(topicKey)
	fallback := defaultTopic(memoryType)
	switch memoryType {
	case types.MemoryUser:
		if strings.HasPrefix(topicKey, "project.") {
			return "", false
		}
		if _, ok := topicTitles[topicKey]; ok && strings.HasPrefix(topicKey, "user.") {
			return topicKey, true
		}
		return fallback, true
	case types.MemoryProject, types.MemoryExperience:
		if strings.HasPrefix(topicKey, "user.") {
			return "", false
		}
		if _, ok := topicTitles[topicKey]; ok && strings.HasPrefix(topicKey, "project.") {
			return topicKey, true
		}
		return fallback, true
	default:
		return "", true
	}
}

func scopeFor(memoryType types.MemoryType, scopeID string) (string, string, bool) {
	switch memoryType {
	case types.MemoryUser:
		return "user", "", true
	case types.MemoryProject, types.MemoryExperience:
		return "project", strings.TrimSpace(scopeID), true
	default:
		return "", "", false
	}
}

func rootTitle(scopeType, scopeID string) string {
	if scopeType == "user" {
		return "用户画像"
	}
	if strings.TrimSpace(scopeID) == "" {
		return "全局项目记忆"
	}
	return "项目画像 · " + scopeID
}

func validMemoryType(memoryType types.MemoryType) bool {
	switch memoryType {
	case types.MemoryUser, types.MemoryProject, types.MemoryTask, types.MemorySession, types.MemoryExperience:
		return true
	default:
		return false
	}
}

func validateInput(input types.MemoryInput) error {
	if !validMemoryType(input.MemoryType) {
		return fmt.Errorf("无效的记忆类型 %q", input.MemoryType)
	}
	if strings.TrimSpace(input.Title) == "" {
		return errors.New("记忆标题不能为空")
	}
	if strings.TrimSpace(input.Content) == "" {
		return errors.New("记忆内容不能为空")
	}
	if input.Importance < 0 || input.Importance > 5 {
		return errors.New("记忆重要性必须在 0 到 5 之间")
	}
	if input.ValidUntil < 0 {
		return errors.New("有效期不能为负数")
	}
	return nil
}

type evidenceInput struct {
	SourceType string
	SourceID   string
	Quote      string
}

func quotePreview(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit])
}

// ---- Dirty marking / tree scaffolding ------------------------------------

func (s *Service) ensureRoot(scopeType, scopeID string, now int64) (*types.MemoryNode, error) {
	return s.store.EnsureMemoryNode(scopeType, scopeID, "root", "", "", rootTitle(scopeType, scopeID), now)
}

func (s *Service) ensureTopic(scopeType, scopeID, topicKey string, root *types.MemoryNode, now int64) (*types.MemoryNode, error) {
	if root == nil {
		var err error
		root, err = s.ensureRoot(scopeType, scopeID, now)
		if err != nil {
			return nil, err
		}
	}
	return s.store.EnsureMemoryNode(scopeType, scopeID, "topic", topicKey, root.ID, TopicTitle(topicKey), now)
}

// markDirty ensures the root (and optionally a topic card) exists and marks it
// dirty. With no topicKey only the root profile card is marked.
func (s *Service) markDirty(scopeType, scopeID, topicKey string, forceUnpin bool, now int64) error {
	if scopeType != "user" && scopeType != "project" {
		return nil
	}
	root, err := s.ensureRoot(scopeType, scopeID, now)
	if err != nil {
		return err
	}
	if err := s.store.MarkMemoryNodeDirty(root.ID, forceUnpin, now); err != nil {
		return err
	}
	if strings.TrimSpace(topicKey) != "" {
		topic, err := s.ensureTopic(scopeType, scopeID, topicKey, root, now)
		if err != nil {
			return err
		}
		if err := s.store.MarkMemoryNodeDirty(topic.ID, forceUnpin, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markMemoryDirty(mem *types.Memory, forceUnpin bool, now int64) {
	if mem == nil {
		return
	}
	scopeType, scopeID, ok := scopeFor(mem.MemoryType, mem.ScopeID)
	if !ok {
		return
	}
	topicKey, _ := NormalizeTopic(mem.MemoryType, mem.TopicKey)
	if topicKey == "" {
		return
	}
	_ = s.markDirty(scopeType, scopeID, topicKey, forceUnpin, now)
}

// BackfillTree assigns topic keys to legacy facts and ensures their scope root
// exists so the asynchronous summarizer can build the initial cards.
func (s *Service) BackfillTree() error {
	now := types.NowMS()
	scopes, err := s.store.ListMemoryTreeScopes()
	if err != nil {
		return err
	}
	for _, scope := range scopes {
		root, err := s.ensureRoot(scope.ScopeType, scope.ScopeID, now)
		if err != nil {
			return err
		}
		facts, err := s.store.ListMemoryScopeFacts(scope.ScopeType, scope.ScopeID, "", 500)
		if err != nil {
			return err
		}
		touchedTopics := map[string]bool{}
		mutatedTopics := map[string]bool{}
		for i := range facts {
			fact := &facts[i]
			topicKey, _ := NormalizeTopic(fact.MemoryType, fact.TopicKey)
			if topicKey == "" {
				continue
			}
			if fact.TopicKey != topicKey {
				fact.TopicKey = topicKey
				if err := s.store.UpdateMemory(fact); err != nil {
					return err
				}
				mutatedTopics[topicKey] = true
			}
			touchedTopics[topicKey] = true
		}
		anyDirty := false
		for topicKey := range touchedTopics {
			topic, err := s.ensureTopic(scope.ScopeType, scope.ScopeID, topicKey, root, now)
			if err != nil {
				return err
			}
			if mutatedTopics[topicKey] && !topic.Dirty {
				if err := s.store.MarkMemoryNodeDirty(topic.ID, false, now); err != nil {
					return err
				}
			}
			if topic.Dirty {
				anyDirty = true
			}
		}
		if anyDirty && !root.Dirty {
			if err := s.store.MarkMemoryNodeDirty(root.ID, false, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- Fact CRUD ------------------------------------------------------------

func (s *Service) Create(input types.MemoryInput) (*types.Memory, error) {
	topicKey, _ := NormalizeTopic(input.MemoryType, input.TopicKey)
	return s.createFact(input, input.SourceType, input.SourceID, []evidenceInput{{
		SourceType: strings.TrimSpace(input.SourceType), SourceID: strings.TrimSpace(input.SourceID),
		Quote: quotePreview(input.Content, 200),
	}}, topicKey, input.SubjectKey, "manual_create", "")
}

func (s *Service) createFact(input types.MemoryInput, primarySourceType, primarySourceID string, evidence []evidenceInput, topicKey, subjectKey, changeKind, candidateID string) (*types.Memory, error) {
	if err := validateInput(input); err != nil {
		return nil, err
	}
	now := types.NowMS()
	if input.ValidUntil > 0 && input.ValidUntil <= now {
		return nil, errors.New("记忆有效期必须晚于当前时间")
	}
	status := strings.TrimSpace(input.Status)
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "archived" {
		return nil, errors.New("记忆状态必须为 active 或 archived")
	}
	sourceType := strings.TrimSpace(primarySourceType)
	if sourceType == "" {
		return nil, errors.New("长期记忆必须记录来源类型")
	}
	if topicKey == "" {
		topicKey, _ = NormalizeTopic(input.MemoryType, input.TopicKey)
	}
	memory := &types.Memory{
		ID: types.NewID("mem"), MemoryType: input.MemoryType, ScopeID: strings.TrimSpace(input.ScopeID),
		TopicKey: topicKey, SubjectKey: strings.TrimSpace(subjectKey),
		Title: strings.TrimSpace(input.Title), Content: strings.TrimSpace(input.Content),
		SourceType: sourceType, SourceID: strings.TrimSpace(primarySourceID), Importance: input.Importance,
		Status: status, ValidUntil: input.ValidUntil, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateMemory(memory); err != nil {
		return nil, err
	}
	s.addEvidence(memory.ID, evidence, now)
	s.markMemoryDirty(memory, false, now)
	s.publish(events.TypeMemoryCreated, memory)
	s.publishTree(memory.MemoryType, memory.ScopeID)
	return memory, nil
}

func (s *Service) addEvidence(memoryID string, evidence []evidenceInput, now int64) {
	if memoryID == "" || len(evidence) == 0 {
		return
	}
	existing, _ := s.store.ListMemorySources(memoryID)
	seen := map[string]bool{}
	for _, src := range existing {
		seen[src.SourceType+"\x00"+src.SourceID+"\x00"+src.Quote] = true
	}
	for _, item := range evidence {
		sourceType := strings.TrimSpace(item.SourceType)
		if sourceType == "" {
			continue
		}
		key := sourceType + "\x00" + strings.TrimSpace(item.SourceID) + "\x00" + strings.TrimSpace(item.Quote)
		if seen[key] {
			continue
		}
		seen[key] = true
		_ = s.store.AddMemorySource(&storage.MemorySource{
			MemoryID: memoryID, SourceType: sourceType, SourceID: strings.TrimSpace(item.SourceID),
			Quote: quotePreview(item.Quote, 200), CreatedAt: now,
		})
	}
}

func (s *Service) Update(input types.MemoryInput) (*types.Memory, error) {
	if strings.TrimSpace(input.ID) == "" {
		return nil, errors.New("记忆 ID 不能为空")
	}
	existing, err := s.store.GetMemory(input.ID)
	if err != nil {
		return nil, err
	}
	old := *existing
	// An update is a full replacement of editable fields. Missing source fields
	// retain their audit origin so provenance cannot be silently erased.
	if strings.TrimSpace(input.Title) == "" {
		input.Title = existing.Title
	}
	if strings.TrimSpace(input.Content) == "" {
		input.Content = existing.Content
	}
	if input.MemoryType == "" {
		input.MemoryType = existing.MemoryType
	}
	if strings.TrimSpace(input.SourceType) == "" {
		input.SourceType = existing.SourceType
	}
	if strings.TrimSpace(input.ScopeID) == "" {
		input.ScopeID = existing.ScopeID
	}
	if input.Status == "" {
		input.Status = existing.Status
	}
	if input.TopicKey == "" {
		input.TopicKey = existing.TopicKey
	}
	if input.SubjectKey == "" {
		input.SubjectKey = existing.SubjectKey
	}
	if err := validateInput(input); err != nil {
		return nil, err
	}
	if input.Status != "active" && input.Status != "archived" {
		return nil, errors.New("记忆状态必须为 active 或 archived")
	}
	topicKey, _ := NormalizeTopic(input.MemoryType, input.TopicKey)
	existing.MemoryType = input.MemoryType
	existing.ScopeID = strings.TrimSpace(input.ScopeID)
	existing.TopicKey = topicKey
	existing.SubjectKey = strings.TrimSpace(input.SubjectKey)
	existing.Title = strings.TrimSpace(input.Title)
	existing.Content = strings.TrimSpace(input.Content)
	existing.SourceType = strings.TrimSpace(input.SourceType)
	if strings.TrimSpace(input.SourceID) != "" {
		existing.SourceID = strings.TrimSpace(input.SourceID)
	}
	existing.Importance = input.Importance
	existing.Status = input.Status
	existing.ValidUntil = input.ValidUntil
	now := types.NowMS()
	existing.UpdatedAt = now
	if err := s.store.AddMemoryRevision(&storage.MemoryRevision{
		MemoryID: old.ID, OldTitle: old.Title, OldContent: old.Content, OldTopicKey: old.TopicKey,
		OldSubjectKey: old.SubjectKey, OldImportance: old.Importance, OldStatus: old.Status,
		OldValidUntil: old.ValidUntil, ChangeKind: "manual_update", CreatedAt: now,
	}); err != nil {
		return nil, err
	}
	if err := s.store.UpdateMemory(existing); err != nil {
		return nil, err
	}
	if old.Content != existing.Content || old.Title != existing.Title {
		s.addEvidence(existing.ID, []evidenceInput{{SourceType: existing.SourceType, SourceID: existing.SourceID, Quote: quotePreview(existing.Content, 200)}}, now)
	}
	s.markMemoryDirty(&old, true, now)
	s.markMemoryDirty(existing, true, now)
	s.publish(events.TypeMemoryUpdated, existing)
	s.publishTree(existing.MemoryType, existing.ScopeID)
	return existing, nil
}

func (s *Service) Delete(id string) error {
	existing, err := s.store.GetMemory(id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteMemory(id); err != nil {
		return err
	}
	s.markMemoryDirty(existing, true, types.NowMS())
	s.publish(events.TypeMemoryDeleted, existing)
	s.publishTree(existing.MemoryType, existing.ScopeID)
	return nil
}

func (s *Service) Get(id string) (*types.Memory, error) {
	return s.store.GetMemory(id)
}

func (s *Service) Search(filter types.MemoryFilter) ([]types.Memory, error) {
	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	if filter.Limit > 100 {
		filter.Limit = 100
	}
	if filter.Status == "" {
		filter.Status = "active"
	}
	if filter.Status == "all" {
		filter.Status = ""
	}
	if filter.MemoryType != "" && !validMemoryType(filter.MemoryType) {
		return nil, fmt.Errorf("无效的记忆类型 %q", filter.MemoryType)
	}
	results, err := s.store.ListMemories(filter)
	if err != nil {
		return nil, err
	}
	if len(results) > 0 {
		ids := make([]string, 0, len(results))
		for _, item := range results {
			ids = append(ids, item.ID)
		}
		_ = s.store.TouchMemories(ids)
	}
	return results, nil
}

// BuildContext is the legacy flat fact context used as a fallback before a
// scope has any derived summaries. New planner calls use BuildPromptContext.
func (s *Service) BuildContext(query, projectID string, maxItems, maxChars int) []types.Memory {
	if maxItems <= 0 {
		maxItems = 4
	}
	if maxChars <= 0 {
		maxChars = 1200
	}
	query = strings.TrimSpace(query)
	candidates, err := s.Search(types.MemoryFilter{Query: query, Status: "active", Limit: maxItems * 3})
	if err != nil {
		return nil
	}
	if len(candidates) == 0 && query != "" {
		candidates, _ = s.ListActive(maxItems * 3)
	}
	out := make([]types.Memory, 0, maxItems)
	used := 0
	for _, item := range candidates {
		if item.MemoryType != types.MemoryUser {
			if item.MemoryType != types.MemoryProject || projectID == "" {
				continue
			}
			if item.ScopeID != "" && item.ScopeID != projectID {
				continue
			}
		}
		cost := len([]rune(item.Title)) + len([]rune(item.Content)) + 16
		if len(out) >= maxItems || used+cost > maxChars {
			break
		}
		out = append(out, item)
		used += cost
	}
	return out
}

// BuildPromptContext returns the compact hierarchical memory block injected
// into the model planner: clean root profile cards plus up to two matching
// topic summaries. Dirty or archived nodes are never included. Atomic facts
// are only fetched on demand through memory.read.
func (s *Service) BuildPromptContext(query, projectID string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 1200
	}
	projectID = strings.TrimSpace(projectID)
	now := types.NowMS()
	type scopeKey struct{ scopeType, scopeID string }
	scopes := []scopeKey{{"user", ""}}
	if projectID != "" {
		scopes = append(scopes, scopeKey{"project", projectID}, scopeKey{"project", ""})
	}
	roots := make([]types.MemoryNode, 0, len(scopes))
	topicCandidates := make([]types.MemoryNode, 0)
	for _, scope := range scopes {
		nodes, err := s.store.ListMemoryNodes(scope.scopeType, scope.scopeID)
		if err != nil {
			continue
		}
		var root *types.MemoryNode
		for i := range nodes {
			node := &nodes[i]
			if now > 0 && node.Layer == "root" {
				root = node
			}
			if node.Layer == "topic" && node.Status == "active" && !node.Dirty && strings.TrimSpace(node.Summary) != "" {
				topicCandidates = append(topicCandidates, *node)
			}
		}
		if root != nil && root.Status == "active" && !root.Dirty && strings.TrimSpace(root.Summary) != "" {
			roots = append(roots, *root)
		}
	}
	// A root archived at the scope level means the whole scope is paused.
	activeScopes := map[scopeKey]bool{}
	for _, scope := range scopes {
		if root, err := s.store.GetMemoryNodeByKey(scope.scopeType, scope.scopeID, "root", ""); err == nil {
			if root.Status == "archived" {
				continue
			}
		}
		activeScopes[scope] = true
	}
	topics := make([]types.MemoryNode, 0, len(topicCandidates))
	for _, topic := range topicCandidates {
		if !activeScopes[scopeKey{topic.ScopeType, topic.ScopeID}] {
			continue
		}
		topics = append(topics, topic)
	}
	terms := queryTerms(query)
	type scored struct {
		node  types.MemoryNode
		score int
	}
	ranked := make([]scored, 0, len(topics))
	for _, topic := range topics {
		text := strings.ToLower(topic.Title + " " + topic.Summary + " " + topic.TopicKey)
		score := 0
		for _, term := range terms {
			if term != "" && strings.Contains(text, term) {
				score += len([]rune(term))
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{node: topic, score: score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].node.UpdatedAt > ranked[j].node.UpdatedAt
	})
	var b strings.Builder
	used := 0
	appendBlock := func(label, nodeID, text string) bool {
		block := "[" + label + "|" + nodeID + "]\n" + strings.TrimSpace(text) + "\n"
		cost := len([]rune(block))
		if used+cost > maxChars {
			return false
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(block)
		used += cost
		return true
	}
	for _, root := range roots {
		label := "用户画像"
		if root.ScopeType == "project" {
			label = "项目画像"
			if root.ScopeID == "" {
				label = "全局项目画像"
			}
		}
		appendBlock(label, root.ID, root.Summary)
	}
	included := 0
	for _, item := range ranked {
		if included >= 2 {
			break
		}
		if appendBlock("相关主题："+item.node.Title, item.node.ID, item.node.Summary) {
			included++
		}
	}
	if b.Len() > 0 {
		return strings.TrimSpace(b.String())
	}
	// No generated summaries yet (or all dirty): fall back to the legacy flat
	// facts so manually created memories keep working until first roll-up.
	flat := s.BuildContext(query, projectID, 6, maxChars)
	if len(flat) == 0 {
		return ""
	}
	var fb strings.Builder
	fb.WriteString("[事实记忆·尚未汇总]\n")
	for _, item := range flat {
		block := "- " + item.Title + "：" + item.Content + "\n"
		if len([]rune(fb.String()))+len([]rune(block)) > maxChars {
			break
		}
		fb.WriteString(block)
	}
	return strings.TrimSpace(fb.String())
}

func queryTerms(query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 24)
	add := func(term string) {
		term = strings.TrimSpace(term)
		if len([]rune(term)) < 2 || len([]rune(term)) > 24 || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}
	var current []rune
	flush := func() {
		if len(current) == 0 {
			return
		}
		segment := string(current)
		runes := []rune(segment)
		if len(runes) <= 4 {
			add(segment)
		} else {
			for n := 2; n <= 3; n++ {
				for i := 0; i+n <= len(runes); i++ {
					add(string(runes[i : i+n]))
				}
			}
		}
		current = current[:0]
	}
	for _, r := range query {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '+' || r == '#' {
			current = append(current, r)
			continue
		}
		if r >= 0x4e00 && r <= 0x9fff {
			current = append(current, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func (s *Service) ListActive(limit int) ([]types.Memory, error) {
	if limit <= 0 {
		limit = 20
	}
	return s.store.ListMemories(types.MemoryFilter{Status: "active", Limit: limit})
}

// ---- Tree management ------------------------------------------------------

func (s *Service) Forest() (*types.MemoryForest, error) {
	forest := &types.MemoryForest{Trees: []types.MemoryTree{}, Other: []types.Memory{}}
	now := types.NowMS()
	scopes, err := s.store.ListMemoryTreeScopes()
	if err != nil {
		return nil, err
	}
	for _, scope := range scopes {
		if _, err := s.ensureRoot(scope.ScopeType, scope.ScopeID, now); err != nil {
			return nil, err
		}
	}
	// Ensure tree entries exist for every legacy fact even when BackfillTree
	// has not been run yet (e.g. a new fixture using an old database snapshot).
	if err := s.BackfillTree(); err != nil {
		return nil, err
	}
	scopes, err = s.store.ListMemoryTreeScopes()
	if err != nil {
		return nil, err
	}
	for _, scope := range scopes {
		nodes, err := s.store.ListMemoryNodes(scope.ScopeType, scope.ScopeID)
		if err != nil {
			return nil, err
		}
		var root types.MemoryNode
		topicsByKey := map[string]*types.MemoryTopic{}
		topicOrder := []string{}
		for _, node := range nodes {
			if node.Layer == "root" {
				root = node
				continue
			}
			if node.Layer == "topic" {
				topicOrder = append(topicOrder, node.TopicKey)
				topicsByKey[node.TopicKey] = &types.MemoryTopic{Node: node, Facts: []types.Memory{}}
			}
		}
		facts, err := s.store.ListMemoryScopeFacts(scope.ScopeType, scope.ScopeID, "", 500)
		if err != nil {
			return nil, err
		}
		for _, fact := range facts {
			topic, ok := topicsByKey[fact.TopicKey]
			if !ok {
				title := TopicTitle(fact.TopicKey)
				if fact.TopicKey == "" {
					title = "未归类"
				}
				topic = &types.MemoryTopic{Node: types.MemoryNode{
					ScopeType: scope.ScopeType, ScopeID: scope.ScopeID, Layer: "topic", TopicKey: fact.TopicKey,
					Title: title, Status: "active", Dirty: true,
				}, Facts: []types.Memory{}}
				topicsByKey[fact.TopicKey] = topic
				topicOrder = append(topicOrder, fact.TopicKey)
			}
			topic.Facts = append(topic.Facts, fact)
		}
		// Stable taxonomy ordering keeps the tree predictable.
		topicRank := func(key string) int {
			for i, def := range TopicDefinitions(scope.ScopeType) {
				if def.Key == key {
					return i
				}
			}
			return len(TopicDefinitions(scope.ScopeType)) + 1
		}
		sort.SliceStable(topicOrder, func(i, j int) bool {
			ri, rj := topicRank(topicOrder[i]), topicRank(topicOrder[j])
			if ri != rj {
				return ri < rj
			}
			return topicOrder[i] < topicOrder[j]
		})
		topics := make([]types.MemoryTopic, 0, len(topicOrder))
		for _, key := range topicOrder {
			topic := topicsByKey[key]
			topics = append(topics, *topic)
		}
		title := "用户画像"
		if scope.ScopeType == "project" {
			title = rootTitle("project", scope.ScopeID)
		}
		forest.Trees = append(forest.Trees, types.MemoryTree{
			ScopeType: scope.ScopeType, ScopeID: scope.ScopeID, Title: title, Root: root, Topics: topics,
		})
	}
	other, err := s.store.ListMemories(types.MemoryFilter{Status: "", Limit: 200})
	if err != nil {
		return nil, err
	}
	for _, item := range other {
		if item.MemoryType == types.MemoryTask || item.MemoryType == types.MemorySession {
			forest.Other = append(forest.Other, item)
		}
	}
	return forest, nil
}

func (s *Service) UpdateNodeState(nodeID, status string, pinned bool) (*types.MemoryNode, error) {
	node, err := s.store.GetMemoryNode(nodeID)
	if err != nil {
		return nil, err
	}
	if status == "" {
		status = node.Status
	}
	if status != "active" && status != "archived" {
		return nil, errors.New("摘要状态必须为 active 或 archived")
	}
	now := types.NowMS()
	if err := s.store.SetMemoryNodeState(nodeID, status, pinned, now); err != nil {
		return nil, err
	}
	node.Status = status
	node.Pinned = pinned
	node.UpdatedAt = now
	if node.Layer == "root" {
		_ = s.markDirty(node.ScopeType, node.ScopeID, "", false, now)
	} else {
		// A topic archive/unarchive or unlock changes what the scope profile
		// should contain; rebuild both the topic and its root card.
		_ = s.markDirty(node.ScopeType, node.ScopeID, node.TopicKey, false, now)
	}
	s.publishTreeName(node.ScopeType, node.ScopeID)
	return node, nil
}

func (s *Service) RebuildNode(nodeID string) error {
	node, err := s.store.GetMemoryNode(nodeID)
	if err != nil {
		return err
	}
	now := types.NowMS()
	if node.Pinned {
		if err := s.store.SetMemoryNodeState(nodeID, node.Status, false, now); err != nil {
			return err
		}
		node.Pinned = false
	}
	nodes, err := s.store.ListMemoryNodes(node.ScopeType, node.ScopeID)
	if err != nil {
		return err
	}
	for _, item := range nodes {
		if node.Layer == "topic" && item.Layer == "topic" && item.TopicKey != node.TopicKey {
			continue
		}
		// Clear the target's stale summary immediately; dirty nodes are skipped
		// during retrieval until the worker rebuilds them.
		if item.ID == node.ID {
			item.Summary = ""
			if err := s.store.SetMemoryNodeSummaryDirect(item.ID, ""); err != nil {
				return err
			}
		}
		// Clearing the root card makes a manual rebuild due immediately instead
		// of waiting for the incremental-summary debounce window.
		if item.Layer == "root" {
			item.Summary = ""
			if err := s.store.SetMemoryNodeSummaryDirect(item.ID, ""); err != nil {
				return err
			}
		}
		if err := s.store.MarkMemoryNodeDirty(item.ID, false, now); err != nil {
			return err
		}
	}
	s.publishTreeName(node.ScopeType, node.ScopeID)
	return nil
}

// ReadNodeForWorkspace returns a read-only detail payload for the memory.read
// tool. Access is confined to the user scope and the current project scope;
// the returned payload is bounded (<=8 facts or <=1200 chars of JSON text).
func (s *Service) ReadNodeForWorkspace(nodeID, workspace string) (map[string]any, error) {
	node, err := s.store.GetMemoryNode(nodeID)
	if err != nil {
		return nil, err
	}
	projectID := s.ProjectScopeForWorkspace(workspace)
	if node.ScopeType == "project" && node.ScopeID != "" && node.ScopeID != projectID {
		return nil, errors.New("该记忆节点属于其他项目，当前会话不可读取")
	}
	if node.ScopeType != "user" && node.ScopeType != "project" {
		return nil, errors.New("不支持的记忆作用域")
	}
	result := map[string]any{
		"node_id": node.ID, "layer": node.Layer, "title": node.Title, "status": node.Status,
		"dirty": node.Dirty, "pinned": node.Pinned,
	}
	if !node.Dirty && strings.TrimSpace(node.Summary) != "" {
		result["summary"] = node.Summary
	}
	if node.Layer == "root" {
		nodes, err := s.store.ListMemoryNodes(node.ScopeType, node.ScopeID)
		if err != nil {
			return nil, err
		}
		topics := make([]map[string]any, 0)
		for _, item := range nodes {
			if item.Layer != "topic" {
				continue
			}
			topic := map[string]any{"node_id": item.ID, "topic_key": item.TopicKey, "title": item.Title, "status": item.Status}
			if !item.Dirty && strings.TrimSpace(item.Summary) != "" {
				topic["summary"] = item.Summary
			}
			topics = append(topics, topic)
		}
		result["topics"] = topics
		return result, nil
	}
	facts, err := s.store.ListMemoryScopeFacts(node.ScopeType, node.ScopeID, "active", 500)
	if err != nil {
		return nil, err
	}
	out := make([]types.Memory, 0, 8)
	used := 0
	for _, fact := range facts {
		if fact.TopicKey != node.TopicKey {
			continue
		}
		cost := len([]rune(fact.Title)) + len([]rune(fact.Content))
		if len(out) >= 8 || used+cost > 1000 {
			break
		}
		out = append(out, fact)
		used += cost
	}
	result["facts"] = out
	return result, nil
}

// ---- Events ---------------------------------------------------------------

func (s *Service) publish(eventType string, memory *types.Memory) {
	if s.bus == nil || memory == nil {
		return
	}
	s.bus.Publish(events.New(eventType, "", "", map[string]any{
		"memory_id": memory.ID, "memory_type": memory.MemoryType, "scope_id": memory.ScopeID,
		"title": memory.Title, "status": memory.Status,
	}))
}

func (s *Service) publishTree(memoryType types.MemoryType, scopeID string) {
	scopeType, scope, ok := scopeFor(memoryType, scopeID)
	if !ok {
		return
	}
	s.publishTreeName(scopeType, scope)
}

func (s *Service) publishTreeName(scopeType, scopeID string) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(events.New(events.TypeMemoryTreeUpdated, "", "", map[string]any{
		"scope_type": scopeType, "scope_id": scopeID,
	}))
}
