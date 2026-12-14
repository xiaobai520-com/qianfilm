package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"qianfilm/internal/apperr"
)

// 本文件对齐原项目 generation-fingerprint.mjs：
//
//	export const generationFingerprint=(base,body)=>createHash('sha256')
//	  .update(JSON.stringify({base,body})).digest('hex');
//
// 作用是把「这次请求到底要生成什么」压缩成一个短指纹，写进 job.input.remoteTask。
// 重试时如果指纹对得上，就**复用服务商那条已经存在的任务**（继续轮询 / 重新下载），
// 而不是重新提交一次；对不上说明镜头或配置改过，必须让用户人工核对。
//
// 之前这里只把 remoteTaskId 放进返回值里，从没写回 job.input，于是所有
// 「请重试查询原任务，不要重复生成」的提示全是空头承诺：点重试走的是新建任务，
// 上游再计一次费（r54 事故）。

// GenerationFingerprint 对齐 generationFingerprint(base, body)。
func GenerationFingerprint(base string, body map[string]any) string {
	payload, err := json.Marshal(map[string]any{"base": base, "body": body})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// GenerationCheckpoint 对齐 generationCheckpoint(base, body, remote, message)：
//   - remote 为空：没有可复用的旧任务，直接算一个本次的指纹返回；
//   - remote 有指纹且与当前一致：复用（返回同一个指纹）；
//   - 不一致：报 409 让用户去核查，绝不悄悄换一个任务重新提交。
//
// alignAppearances 对应原版那段「造型顺序抖动不算改动」的容错：把 body 里那些
// 顺序会被随机化的字段尝试重排一次，若重排后指纹一致就认为配置没变。
func GenerationCheckpoint(base string, body map[string]any, remote any, message string) (string, error) {
	fingerprint := GenerationFingerprint(base, body)
	if remote == nil {
		return fingerprint, nil
	}
	m, ok := remote.(map[string]any)
	if !ok {
		return fingerprint, nil
	}
	want := strOf(m["fingerprint"])
	if want == "" {
		return fingerprint, nil
	}
	if want == fingerprint {
		return want, nil
	}
	// 顺序敏感字段的容错：逐个把数组倒一次再比，命中即视为未变化。
	if restored := reorderTolerantFingerprint(base, body, want); restored != "" {
		return restored, nil
	}
	return "", apperr.WithStatus(409, message)
}

// reorderTolerantFingerprint 尝试对 body 里可能被随机化的数组做一次重排，
// 看能否复现旧指纹。只处理 content / reference_images 这两个已知会抖动的字段。
func reorderTolerantFingerprint(base string, body map[string]any, want string) string {
	var try func(key string) string
	try = func(key string) string {
		items, ok := body[key].([]any)
		if !ok || len(items) < 2 {
			return ""
		}
		reversed := make([]any, len(items))
		for i, it := range items {
			reversed[len(items)-1-i] = it
		}
		clone := make(map[string]any, len(body))
		for k, v := range body {
			clone[k] = v
		}
		clone[key] = reversed
		if fp := GenerationFingerprint(base, clone); fp == want {
			return fp
		}
		return ""
	}
	for _, key := range []string{"content", "reference_images"} {
		if fp := try(key); fp != "" {
			return fp
		}
	}
	return ""
}

// RemoteTaskFrom 从 job.input 里取出可复用的远端任务快照（原版 job.input.remoteTask）。
// 没有就返回 nil，调用方走正常提交路径。
func RemoteTaskFrom(input map[string]any) any {
	if input == nil {
		return nil
	}
	if v, ok := input["remoteTask"]; ok && v != nil {
		return v
	}
	return nil
}

// RemoteTaskID 读 remoteTask.id（前端只做展示，逻辑判断一律用指纹）。
func RemoteTaskID(remote any) string {
	if m, ok := remote.(map[string]any); ok {
		return strOf(m["id"])
	}
	return ""
}
