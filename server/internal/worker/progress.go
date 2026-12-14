package worker

import (
	"context"
	"math"
	"sync"
	"time"

	"qianfilm/internal/model"
)

// progressHeartbeat 在「provider 长时间不回调」的空档里维持进度推进。
//
// 背景：故事大纲/分集剧本是**一次**大模型调用，资产识别、视频生成也常常是
// 「提交 → 轮询 → 下载」三个阶段只有 3 个里程碑。provider 只在开始时给一次
// 10%，之后几十秒到几分钟没有任何回调，前端进度条就钉在原地看着像卡死。
//
// 这里用指数衰减曲线兜底：越往后越慢但永不停滞，只增不减；provider 的真实回调
// 优先（取 max，不会因为心跳跑到前面而丢里程碑）；上限 88 留出余量，让 finish()
// 写 100 时还有可感知的收尾。
type progressHeartbeat struct {
	store *Store
	job   *model.Job
	tau   float64 // 时间常数（秒）：t=tau 时完成约 63% 的剩余行程

	mu       sync.Mutex
	reported int // provider 上报过的最大值
	sent     int // 已经写进库的最大值

	once   sync.Once
	stopCh chan struct{}
	wg     sync.WaitGroup
}

const (
	hbFloor = 10
	hbCeil  = 88
)

// heartbeatTau 按任务类型给时间常数。
//
// 视频渲染动辄几分钟，用慢曲线，否则开头就冲到 80% 然后干等；
// 单次文本/配音调用通常 30–90s，用快曲线，让进度尽快走到「快好了」的区间。
func heartbeatTau(kind string) float64 {
	switch kind {
	case "video":
		return 120
	case "assets", "image", "images", "batch":
		return 55
	case "outline", "script":
		// 大纲/剧本在网关推理模型下实测 5-6 分钟（含 reasoning）。
		// tau=35 时 2 分钟就冲到 87% 然后停 4 分钟，用户以为卡死。
		// tau=110：60s≈31%、3min≈63%、6min≈82%，全程都在缓动。
		return 110
	default: // 其余一次性调用
		return 35
	}
}

func newHeartbeat(store *Store, job *model.Job, kind string) *progressHeartbeat {
	return &progressHeartbeat{
		store:    store,
		job:      job,
		tau:      heartbeatTau(kind),
		reported: hbFloor,
		sent:     hbFloor,
		stopCh:   make(chan struct{}),
	}
}

// observe 记录 provider 上报的真实进度（只记最大值）。
func (h *progressHeartbeat) observe(percent int) {
	if percent < 0 {
		return
	}
	if percent > 100 {
		percent = 100
	}
	h.mu.Lock()
	if percent > h.reported {
		h.reported = percent
	}
	h.mu.Unlock()
}

// target 给出 elapsed 时刻曲线应有的进度。
//
// p = floor + (ceil-floor) * (1 - e^(-t/tau))：t=0 时斜率最大、越接近上限越慢，
// 但导数恒大于 0，所以进度条永远在动。tau=35s 时：10s≈29%、30s≈54%、
// 60s≈74%、120s≈85%。
//
// 必须四舍五入而不是截断：曲线只会无限逼近 hbCeil，截断就永远停在 87
// （88 永远取不到），一批跑几分钟时进度条和「最后更新」都会一起冻结，
// 看起来就跟死了一样 —— 这正是「怎么卡在 87% 不动了」的直接原因。
func (h *progressHeartbeat) target(elapsed time.Duration) int {
	ratio := 1 - math.Exp(-elapsed.Seconds()/h.tau)
	v := float64(hbFloor) + float64(hbCeil-hbFloor)*ratio
	if v > hbCeil {
		v = hbCeil
	}
	return int(math.Round(v))
}

// hbRefreshEvery 进度不再变化时，仍按这个间隔刷新一次 updated_at。
//
// 目的是让前端能重算「本批已用 N 分 M 秒」：只写不变的 progress 也足够，
// 因为 SSE 推送的是整个 job（含 execution 里的计时基准）。
const hbRefreshEvery = 10 * time.Second

func (h *progressHeartbeat) start(ctx context.Context) {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		begin := time.Now()
		lastWrite := begin
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.stopCh:
				return
			case <-ticker.C:
				v := h.target(time.Since(begin))
				h.mu.Lock()
				if h.reported > v {
					v = h.reported
				}
				changed := v > h.sent
				if changed {
					h.sent = v
				}
				h.mu.Unlock()
				// 进度没变也要隔 10 秒写一次：刷新 updated_at，让「本批已用」继续走。
				if !changed && time.Since(lastWrite) < hbRefreshEvery {
					continue
				}
				lastWrite = time.Now()
				// 用带状态条件的写入：任务被取消后这里会返回 errJobInactive，
				// 心跳自行退出，绝不会把 cancelled 改回 running。
				if err := h.store.setLiveProgress(ctx, h.job, v); err != nil {
					return
				}
			}
		}
	}()
}

// stop 停掉心跳并等待 goroutine 退出。
//
// 必须阻塞等待：否则 finish() 刚写完 completed/100，还在路上的心跳 tick 会把
// 任务改回 running/88，前端就会看到「已完成」闪一下又变成进行中。
// 可重复调用（defer + 显式调用各一次）。
func (h *progressHeartbeat) stop() {
	h.once.Do(func() { close(h.stopCh) })
	h.wg.Wait()
}
