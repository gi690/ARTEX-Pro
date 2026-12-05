package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/wpsec/ARTEX-local/db"
)

const maxKnowledgeRequestBytes = 64 << 10
var knowledgeSecretPattern = regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|password|client[_-]?secret)\s*[:=]\s*[^\s,;]+`)
var knowledgePrivateKeyPattern = regexp.MustCompile(`-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----`)

type knowledgeRequest struct {
	Kind                 string         `json:"kind"`
	Topic                string         `json:"topic"`
	Title                string         `json:"title"`
	Content              string         `json:"content"`
	Tags                 []string       `json:"tags"`
	SourceConversationID *int64         `json:"source_conversation_id"`
	CheckpointState      map[string]any `json:"checkpoint_state"`
}

func validateKnowledgeText(values ...string) error {
	for _, value := range values {
		if knowledgeSecretPattern.MatchString(value) || knowledgePrivateKeyPattern.MatchString(value) {
			return fmt.Errorf("possible secret detected; remove API keys, passwords, tokens, and private keys before saving")
		}
	}
	return nil
}

func (s *Server) pgListKnowledge(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w); if pg == nil { return }
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if kind != "" && kind != "note" && kind != "checkpoint" { writeErr(w, 400, "kind must be note or checkpoint"); return }
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := pg.ListKnowledge(r.URL.Query().Get("q"), kind, limit)
	if err != nil { writeErr(w, 500, err.Error()); return }
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) pgCreateKnowledge(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w); if pg == nil { return }
	r.Body = http.MaxBytesReader(w, r.Body, maxKnowledgeRequestBytes)
	var req knowledgeRequest
	if err := decode(r, &req); err != nil { writeErr(w, 400, err.Error()); return }
	req.Kind = strings.TrimSpace(req.Kind); if req.Kind == "" { req.Kind = "note" }
	if req.Kind != "note" && req.Kind != "checkpoint" { writeErr(w, 400, "kind must be note or checkpoint"); return }
	req.Topic, req.Title = strings.TrimSpace(req.Topic), strings.TrimSpace(req.Title)
	if req.Tags == nil { req.Tags = []string{} }
	if req.Title == "" || utf8.RuneCountInString(req.Title) > 200 { writeErr(w, 400, "title is required and must be at most 200 characters"); return }
	if utf8.RuneCountInString(req.Topic) > 120 { writeErr(w, 400, "topic must be at most 120 characters"); return }
	if utf8.RuneCountInString(req.Content) > 30000 { writeErr(w, 400, "content must be at most 30000 characters"); return }
	if len(req.Tags) > 20 { writeErr(w, 400, "at most 20 tags are allowed"); return }
	for i, tag := range req.Tags { req.Tags[i] = strings.TrimSpace(tag); if req.Tags[i] == "" || utf8.RuneCountInString(req.Tags[i]) > 40 { writeErr(w, 400, "tags must be 1-40 characters"); return }; if err := validateKnowledgeText(req.Tags[i]); err != nil { writeErr(w, 400, err.Error()); return } }
	state, _ := json.Marshal(req.CheckpointState)
	if err := validateKnowledgeText(req.Topic, req.Title, req.Content, string(state)); err != nil { writeErr(w, 400, err.Error()); return }
	if req.SourceConversationID != nil {
		c, err := pg.GetConversation(*req.SourceConversationID)
		if err != nil { writeErr(w, 500, err.Error()); return }
		if c == nil { writeErr(w, 400, "source conversation not found"); return }
	}
	item, err := pg.CreateKnowledge(&db.KnowledgeItem{Kind:req.Kind, Topic:req.Topic, Title:req.Title, Content:req.Content,
		Tags:req.Tags, SourceConversationID:req.SourceConversationID, CheckpointState:req.CheckpointState})
	if err != nil { writeErr(w, 500, err.Error()); return }
	writeJSON(w, 201, item)
}

func (s *Server) pgGetKnowledge(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w); if pg == nil { return }
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); if err != nil || id < 1 { writeErr(w, 400, "bad knowledge id"); return }
	item, err := pg.GetKnowledge(id); if err != nil { writeErr(w, 500, err.Error()); return }
	if item == nil { writeErr(w, 404, "knowledge item not found"); return }
	writeJSON(w, 200, item)
}

func (s *Server) pgUpdateKnowledge(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w); if pg == nil { return }
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); if err != nil || id < 1 { writeErr(w, 400, "bad knowledge id"); return }
	r.Body = http.MaxBytesReader(w, r.Body, maxKnowledgeRequestBytes)
	var req struct {
		Kind *string `json:"kind"`; Topic *string `json:"topic"`; Title *string `json:"title"`
		Content *string `json:"content"`; Tags *[]string `json:"tags"`; CheckpointState *map[string]any `json:"checkpoint_state"`
	}
	if err := decode(r, &req); err != nil { writeErr(w, 400, err.Error()); return }
	if req.Kind != nil { v:=strings.TrimSpace(*req.Kind); if v!="note" && v!="checkpoint" { writeErr(w,400,"kind must be note or checkpoint"); return }; req.Kind=&v }
	if req.Topic != nil { v:=strings.TrimSpace(*req.Topic); if utf8.RuneCountInString(v)>120 { writeErr(w,400,"topic too long"); return }; req.Topic=&v }
	if req.Title != nil { v:=strings.TrimSpace(*req.Title); if v=="" || utf8.RuneCountInString(v)>200 { writeErr(w,400,"title is required and must be at most 200 characters"); return }; req.Title=&v }
	if req.Content != nil && utf8.RuneCountInString(*req.Content)>30000 { writeErr(w,400,"content too long"); return }
	var stateText string
	if req.CheckpointState != nil { b,_:=json.Marshal(*req.CheckpointState); stateText=string(b) }
	values:=[]string{}; if req.Topic!=nil {values=append(values,*req.Topic)}; if req.Title!=nil {values=append(values,*req.Title)}; if req.Content!=nil {values=append(values,*req.Content)}; if req.CheckpointState!=nil {values=append(values,stateText)}
	if err:=validateKnowledgeText(values...); err!=nil {writeErr(w,400,err.Error());return}
	if req.Tags!=nil { if len(*req.Tags)>20 {writeErr(w,400,"at most 20 tags are allowed");return}; for i,t:=range *req.Tags {(*req.Tags)[i]=strings.TrimSpace(t); if (*req.Tags)[i]=="" || utf8.RuneCountInString((*req.Tags)[i])>40 {writeErr(w,400,"invalid tag");return}; if err:=validateKnowledgeText((*req.Tags)[i]); err!=nil {writeErr(w,400,err.Error());return}}}
	item,err:=pg.UpdateKnowledge(id,db.KnowledgePatch{Kind:req.Kind,Topic:req.Topic,Title:req.Title,Content:req.Content,Tags:req.Tags,CheckpointState:req.CheckpointState})
	if err!=nil {writeErr(w,500,err.Error());return}; if item==nil {writeErr(w,404,"knowledge item not found");return}; writeJSON(w,200,item)
}

func (s *Server) pgDeleteKnowledge(w http.ResponseWriter, r *http.Request) {
	pg:=s.pg(w); if pg==nil{return}
	id,err:=strconv.ParseInt(r.PathValue("id"),10,64); if err!=nil || id<1 {writeErr(w,400,"bad knowledge id");return}
	ok,err:=pg.DeleteKnowledge(id); if err!=nil {writeErr(w,500,err.Error());return}; if !ok {writeErr(w,404,"knowledge item not found");return}; writeJSON(w,200,map[string]any{"deleted":id})
}

func (s *Server) pgExportKnowledge(w http.ResponseWriter, r *http.Request) {
	pg:=s.pg(w); if pg==nil{return}
	items,err:=pg.ListKnowledge("", "", 5000); if err!=nil {writeErr(w,500,err.Error());return}
	var b strings.Builder
	b.WriteString("# ARTEX Shared Knowledge Library\n\n")
	for _,item:=range items {fmt.Fprintf(&b,"## %s\n\n",item.Title); if item.Topic!="" {fmt.Fprintf(&b,"**Topic:** %s\n\n",item.Topic)}; if len(item.Tags)>0 {fmt.Fprintf(&b,"**Tags:** %s\n\n",strings.Join(item.Tags,", "))}; if item.Kind=="checkpoint" {fmt.Fprintf(&b,"**Checkpoint state:** `%s`\n\n",mustJSON(item.CheckpointState))}; b.WriteString(item.Content+"\n\n---\n\n")}
	w.Header().Set("Content-Type","text/markdown; charset=utf-8"); w.Header().Set("Content-Disposition",`attachment; filename="artex-knowledge.md"`); w.WriteHeader(200); _,_=w.Write([]byte(b.String()))
}

func mustJSON(v any) string { b,err:=json.Marshal(v); if err!=nil{return "{}"}; return string(b) }
