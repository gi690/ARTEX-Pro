"use client";

import * as React from "react";
import { BookOpenIcon, CopyIcon, DownloadIcon, PencilIcon, PlusIcon, SaveIcon, Trash2Icon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import type { KnowledgeItem } from "@/lib/types";

export function KnowledgeLibrary({ conversationId }: { conversationId?: number | null }) {
  const [open, setOpen] = React.useState(false);
  const [items, setItems] = React.useState<KnowledgeItem[]>([]);
  const [query, setQuery] = React.useState("");
  const [kind, setKind] = React.useState<"note" | "checkpoint">("note");
  const [topic, setTopic] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [content, setContent] = React.useState("");
  const [tags, setTags] = React.useState("");
  const [editingId, setEditingId] = React.useState<number | null>(null);
  const [checkpointStatus, setCheckpointStatus] = React.useState("in_progress");
  const [progress, setProgress] = React.useState("0");
  const [completedSteps, setCompletedSteps] = React.useState("");
  const [pendingSteps, setPendingSteps] = React.useState("");
  const [lastOutput, setLastOutput] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback(async () => {
    const result = await api.listKnowledge(query);
    setItems(result);
  }, [query]);

  React.useEffect(() => {
    if (open) void load().catch((error) => toast.error(error instanceof Error ? error.message : "加载知识库失败"));
  }, [open, load]);

  function resetForm() {
    setEditingId(null); setKind("note"); setTopic(""); setTitle(""); setContent(""); setTags("");
    setCheckpointStatus("in_progress"); setProgress("0"); setCompletedSteps(""); setPendingSteps(""); setLastOutput("");
  }

  function edit(item: KnowledgeItem) {
    setEditingId(item.id); setKind(item.kind); setTopic(item.topic); setTitle(item.title);
    setContent(item.content); setTags(item.tags.join(", "));
    const state = item.checkpoint_state ?? {};
    setCheckpointStatus(String(state.status ?? "in_progress"));
    setProgress(String(state.progress ?? 0));
    setCompletedSteps(Array.isArray(state.completed_steps) ? state.completed_steps.join("\n") : "");
    setPendingSteps(Array.isArray(state.pending_steps) ? state.pending_steps.join("\n") : "");
    setLastOutput(String(state.last_successful_output ?? ""));
  }

  async function save() {
    if (!title.trim()) { toast.error("请输入标题"); return; }
    setBusy(true);
    try {
      const input = { kind, topic: topic.trim(), title: title.trim(), content,
        tags: tags.split(",").map((tag) => tag.trim()).filter(Boolean),
        ...(conversationId ? { source_conversation_id: conversationId } : {}),
        checkpoint_state: kind === "checkpoint" ? { status: checkpointStatus, progress: Math.max(0, Math.min(100, Number(progress) || 0)), completed_steps: completedSteps.split("\n").map((line) => line.trim()).filter(Boolean), pending_steps: pendingSteps.split("\n").map((line) => line.trim()).filter(Boolean), last_successful_output: lastOutput } : {},
      };
      if (editingId !== null) await api.updateKnowledge(editingId, input);
      else await api.createKnowledge(input);
      toast.success(editingId !== null ? "已更新知识条目" : "已保存到共享知识库");
      resetForm(); await load();
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "保存失败");
    } finally { setBusy(false); }
  }

  async function copy(item: KnowledgeItem) {
    try { await navigator.clipboard.writeText(`# ${item.title}\n\n${item.content}`); toast.success("已复制，可粘贴到其他对话"); }
    catch { toast.error("复制失败，请手动选择内容"); }
  }

  async function remove(item: KnowledgeItem) {
    if (!window.confirm(`删除“${item.title}”？`)) return;
    try { await api.deleteKnowledge(item.id); toast.success("已删除"); await load(); if (editingId === item.id) resetForm(); }
    catch (error) { toast.error(error instanceof Error ? error.message : "删除失败"); }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => { setOpen(next); if (!next) resetForm(); }}>
      <DialogTrigger asChild>
        <Button size="sm" variant="outline" className="w-full">
          <BookOpenIcon data-icon="inline-start" /> 共享知识库
        </Button>
      </DialogTrigger>
      <DialogContent className="max-w-3xl">
        <DialogHeader>
          <DialogTitle>共享知识库</DialogTitle>
          <DialogDescription>保存的笔记和任务检查点可从 ARTEX 的不同对话中查看。不要保存密码、API 密钥或令牌。</DialogDescription>
        </DialogHeader>
        <div className="grid min-h-0 gap-4 md:grid-cols-[minmax(0,1fr)_minmax(16rem,1fr)]">
          <div className="flex min-h-0 flex-col gap-2">
            <Input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="搜索标题、主题、内容或标签…" />
            <ScrollArea className="h-64 rounded-md border p-2">
              <div className="flex flex-col gap-2">
                {items.length === 0 && <p className="text-muted-foreground p-3 text-center text-xs">没有匹配的条目</p>}
                {items.map((item) => (
                  <div key={item.id} className="rounded-md border p-2">
                    <div className="flex items-start gap-2">
                      <button type="button" className="min-w-0 flex-1 text-left" onClick={() => edit(item)}>
                        <span className="block truncate text-sm font-medium">{item.title}</span>
                        <span className="text-muted-foreground block text-xs">{item.topic || "未分类"} · {item.kind === "checkpoint" ? "检查点" : "笔记"}</span>
                        <span className="text-muted-foreground mt-1 line-clamp-2 block whitespace-pre-wrap text-xs">{item.content}</span>
                      </button>
                      <Button size="icon-sm" variant="ghost" aria-label="复制到其他对话" onClick={() => void copy(item)}><CopyIcon /></Button>
                      <Button size="icon-sm" variant="ghost" aria-label="编辑" onClick={() => edit(item)}><PencilIcon /></Button>
                      <Button size="icon-sm" variant="ghost" aria-label="删除" onClick={() => void remove(item)}><Trash2Icon /></Button>
                    </div>
                  </div>
                ))}
              </div>
            </ScrollArea>
            <Button size="sm" variant="outline" onClick={() => void api.exportKnowledge().catch((error) => toast.error(error instanceof Error ? error.message : "导出失败"))}>
              <DownloadIcon data-icon="inline-start" /> 导出 Markdown
            </Button>
          </div>
          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between gap-2">
              <span className="text-sm font-medium">{editingId === null ? "新增条目" : `编辑 #${editingId}`}</span>
              <Button size="sm" variant="ghost" onClick={resetForm}><PlusIcon data-icon="inline-start" /> 新建</Button>
            </div>
            <select className="h-8 rounded-lg border border-input bg-background px-2 text-sm" value={kind} onChange={(event) => setKind(event.target.value as "note" | "checkpoint")}>
              <option value="note">笔记</option>
              <option value="checkpoint">任务检查点</option>
            </select>
            <Input value={topic} onChange={(event) => setTopic(event.target.value)} placeholder="主题（可选）" maxLength={120} />
            <Input value={title} onChange={(event) => setTitle(event.target.value)} placeholder="标题" maxLength={200} />
            <Textarea value={content} onChange={(event) => setContent(event.target.value)} placeholder="记录有用的知识、决策或当前进度…" maxLength={30000} className="min-h-28" />
            {kind === "checkpoint" && (
              <div className="flex flex-col gap-2 rounded-md border p-2">
                <span className="text-xs font-medium">检查点状态</span>
                <select className="h-8 rounded-lg border border-input bg-background px-2 text-sm" value={checkpointStatus} onChange={(event) => setCheckpointStatus(event.target.value)}>
                  <option value="in_progress">进行中</option><option value="blocked">已阻塞</option><option value="completed">已完成</option>
                </select>
                <Input type="number" min="0" max="100" value={progress} onChange={(event) => setProgress(event.target.value)} placeholder="进度百分比" />
                <Textarea value={completedSteps} onChange={(event) => setCompletedSteps(event.target.value)} placeholder="已完成步骤（每行一项）" />
                <Textarea value={pendingSteps} onChange={(event) => setPendingSteps(event.target.value)} placeholder="待处理步骤（每行一项）" />
                <Textarea value={lastOutput} onChange={(event) => setLastOutput(event.target.value)} placeholder="最后一次成功结果（可选）" />
              </div>
            )}
            <Input value={tags} onChange={(event) => setTags(event.target.value)} placeholder="标签，用逗号分隔" />
            <p className="text-muted-foreground text-xs">最多 20 个标签；不要粘贴凭据或私密信息。</p>
            <DialogFooter>
              <Button size="sm" onClick={() => void save()} disabled={busy || !title.trim()}>
                <SaveIcon data-icon="inline-start" /> {busy ? "保存中…" : "保存"}
              </Button>
            </DialogFooter>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
