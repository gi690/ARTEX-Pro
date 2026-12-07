package db

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// KnowledgeItem is a shared note or a task checkpoint, visible across conversations.
type KnowledgeItem struct {
	ID                    int64          `json:"id"`
	Kind                  string         `json:"kind"`
	Topic                 string         `json:"topic"`
	Title                 string         `json:"title"`
	Content               string         `json:"content"`
	Tags                  []string       `json:"tags"`
	SourceConversationID  *int64         `json:"source_conversation_id,omitempty"`
	CheckpointState       map[string]any `json:"checkpoint_state"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
}

type KnowledgePatch struct {
	Kind            *string
	Topic           *string
	Title           *string
	Content         *string
	Tags            *[]string
	CheckpointState *map[string]any
}

const knowledgeColumns = `id, kind, topic, title, content, tags, source_conversation_id,
checkpoint_state, created_at, updated_at`

func scanKnowledge(row interface{ Scan(...any) error }) (*KnowledgeItem, error) {
	item := &KnowledgeItem{}
	var state []byte
	if err := row.Scan(&item.ID, &item.Kind, &item.Topic, &item.Title, &item.Content,
		&item.Tags, &item.SourceConversationID, &state, &item.CreatedAt, &item.UpdatedAt); err != nil {
		if err == sql.ErrNoRows { return nil, nil }
		return nil, err
	}
	item.CheckpointState = map[string]any{}
	if len(state) > 0 { if err := json.Unmarshal(state, &item.CheckpointState); err != nil { return nil, err } }
	if item.Tags == nil { item.Tags = []string{} }
	return item, nil
}

func (d *DB) ListKnowledge(query, kind string, limit int) ([]*KnowledgeItem, error) {
	if limit < 1 || limit > 5000 { limit = 50 }
	query = strings.TrimSpace(query)
	rows, err := d.Query(`SELECT `+knowledgeColumns+` FROM knowledge_items
WHERE ($1 = '' OR title ILIKE '%' || $1 || '%' OR topic ILIKE '%' || $1 || '%'
 OR content ILIKE '%' || $1 || '%' OR EXISTS (SELECT 1 FROM unnest(tags) AS tag(value) WHERE value ILIKE '%' || $1 || '%'))
AND ($2 = '' OR kind = $2)
ORDER BY updated_at DESC, id DESC LIMIT $3`, query, kind, limit)
	if err != nil { return nil, err }
	defer rows.Close()
	out := make([]*KnowledgeItem, 0)
	for rows.Next() {
		item, err := scanKnowledge(rows); if err != nil { return nil, err }
		out = append(out, item)
	}
	return out, rows.Err()
}

func (d *DB) GetKnowledge(id int64) (*KnowledgeItem, error) {
	return scanKnowledge(d.QueryRow(`SELECT `+knowledgeColumns+` FROM knowledge_items WHERE id=$1`, id))
}

func (d *DB) CreateKnowledge(item *KnowledgeItem) (*KnowledgeItem, error) {
	state, err := json.Marshal(item.CheckpointState)
	if err != nil { return nil, err }
	if item.CheckpointState == nil { state = []byte("{}") }
	return scanKnowledge(d.QueryRow(`INSERT INTO knowledge_items
(kind, topic, title, content, tags, source_conversation_id, checkpoint_state)
VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb) RETURNING `+knowledgeColumns,
		item.Kind, item.Topic, item.Title, item.Content, item.Tags, item.SourceConversationID, string(state)))
}

func (d *DB) UpdateKnowledge(id int64, patch KnowledgePatch) (*KnowledgeItem, error) {
	var state any
	if patch.CheckpointState != nil {
		raw, err := json.Marshal(*patch.CheckpointState); if err != nil { return nil, err }; state = string(raw)
	}
	return scanKnowledge(d.QueryRow(`UPDATE knowledge_items SET
kind=COALESCE($2,kind), topic=COALESCE($3,topic), title=COALESCE($4,title),
content=COALESCE($5,content), tags=COALESCE($6,tags),
checkpoint_state=COALESCE($7::jsonb,checkpoint_state)
WHERE id=$1 RETURNING `+knowledgeColumns, id, patch.Kind, patch.Topic, patch.Title,
		patch.Content, patch.Tags, state))
}

func (d *DB) DeleteKnowledge(id int64) (bool, error) {
	res, err := d.Exec(`DELETE FROM knowledge_items WHERE id=$1`, id)
	if err != nil { return false, err }
	n, err := res.RowsAffected()
	return n > 0, err
}
