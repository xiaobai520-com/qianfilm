package provider

import "context"

// ProgressFunc 是任务进度回调（0–100）。worker 注入后，生成函数在
// 轮询服务商/分批推进时回调，最终落到 job.progress 并经 SSE 推送给前端，
// 从而替代前端轮询。
type ProgressFunc func(percent int)

type progressKey struct{}

// WithProgress 把进度回调挂到 context。生成函数从 context 取值，有则调用。
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, fn)
}

// reportProgress 从 context 取进度回调并调用（nil 安全）。重复值直接跳过。
func reportProgress(ctx context.Context, percent int) {
	fn, _ := ctx.Value(progressKey{}).(ProgressFunc)
	if fn != nil {
		fn(percent)
	}
}

// Stage 分批任务的「当前阶段」上报。
//
// 只报百分比不够：分镜一批要跑几十秒到几分钟，横幅上只有「87%」时，
// 用户根本分不清是在等模型、还是在保存。带上批序号和阶段后，任务横幅能显示
// 「文字分析 · 第 10/11 批 · 总用时 4 分 12 秒」「等待文字模型返回 · 本批已用 2 分 30 秒」。
type Stage struct {
	Phase string // provider=等模型返回，saving=校验并保存
	Index int    // 0 起的批序号
	Total int    // 总批数
}

// StageFunc 是阶段回调。worker 注入后写入 job.input.execution。
type StageFunc func(Stage)

type stageKey struct{}

// WithStage 把阶段回调挂到 context。
func WithStage(ctx context.Context, fn StageFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, stageKey{}, fn)
}

// reportStage 从 context 取阶段回调并调用（nil 安全）。
func reportStage(ctx context.Context, s Stage) {
	fn, _ := ctx.Value(stageKey{}).(StageFunc)
	if fn != nil {
		fn(s)
	}
}

// BatchPersistFunc 是分镜分批的「中间落库」回调。
//
// 分镜是一批一批生成的，原来要等全部批次跑完才一次性写库：一集 13 批、
// 十来分钟里界面上什么都看不到，中途任何一批失败前面全白跑。
// worker 注入这个回调后，每完成一批就把「目前累计的镜头」写进项目，
// 用户能边生成边看到分镜一条条长出来。
//
// shots 是已完成批次的合并结果，时长/分段还没做整集平衡（最后 finish 会再平衡一次）。
type BatchPersistFunc func(done, total int, shots []map[string]any, videoSegments, shotTiming any)

type batchPersistKey struct{}

// WithBatchPersist 把中间落库回调挂到 context。
func WithBatchPersist(ctx context.Context, fn BatchPersistFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, batchPersistKey{}, fn)
}

// persistStoryboardBatch 从 context 取回调并调用（nil 安全）。
// merged 为 mergeStoryboardCheckpoint 的结果。
func persistStoryboardBatch(ctx context.Context, done, total int, merged map[string]any) {
	fn, _ := ctx.Value(batchPersistKey{}).(BatchPersistFunc)
	if fn == nil {
		return
	}
	shots := shotMapsOf(merged["shots"])
	fn(done, total, shots, merged["videoSegments"], merged["shotTiming"])
}
