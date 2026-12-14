// Package queue stores ready task IDs and transient execution progress in Redis.
package queue

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const readyKey = "qianfilm:queue:ready"

type Redis struct{ client *redis.Client }

func New(client *redis.Client) *Redis { return &Redis{client: client} }

// Ready is the portion of a SQL job needed to schedule it.
type Ready struct {
	ID        string
	CreatedAt time.Time
}

// Enqueue deduplicates by job ID and retains the SQL queue's oldest-first order.
func (q *Redis) Enqueue(ctx context.Context, jobs ...Ready) error {
	if len(jobs) == 0 {
		return nil
	}
	items := make([]redis.Z, 0, len(jobs))
	for _, job := range jobs {
		items = append(items, redis.Z{Score: float64(job.CreatedAt.UnixMicro()), Member: job.ID})
	}
	return q.client.ZAdd(ctx, readyKey, items...).Err()
}

func (q *Redis) Dequeue(ctx context.Context) (string, error) {
	items, err := q.client.ZPopMin(ctx, readyKey, 1).Result()
	if err != nil || len(items) == 0 {
		return "", err
	}
	id, _ := items[0].Member.(string)
	return id, nil
}

type Progress struct {
	Percent   int
	UpdatedAt time.Time
}

func progressKey(jobID, runID string) string { return "qianfilm:progress:" + jobID + ":" + runID }

// A newer dispatch receives a new run ID, so a late heartbeat from an earlier
// batch item cannot appear in the current task.
func (q *Redis) SetProgress(ctx context.Context, jobID, runID string, progress Progress) (Progress, error) {
	values, err := updateProgress.Run(ctx, q.client, []string{progressKey(jobID, runID)}, progress.Percent, progress.UpdatedAt.UnixMicro()).Slice()
	if err != nil {
		return Progress{}, err
	}
	return decodeProgress(values), nil
}

func (q *Redis) GetProgress(ctx context.Context, jobID, runID string) Progress {
	values, err := q.client.HMGet(ctx, progressKey(jobID, runID), "percent", "at").Result()
	if err != nil {
		return Progress{}
	}
	return decodeProgress(values)
}

func decodeProgress(values []any) Progress {
	if len(values) != 2 {
		return Progress{}
	}
	percent, _ := values[0].(string)
	updated, _ := values[1].(string)
	n, _ := strconv.Atoi(percent)
	at, err := strconv.ParseInt(updated, 10, 64)
	if err != nil {
		return Progress{}
	}
	return Progress{Percent: n, UpdatedAt: time.UnixMicro(at)}
}

var updateProgress = redis.NewScript(`
local percent = ARGV[1]
local at = ARGV[2]
local previous = redis.call('HMGET', KEYS[1], 'percent', 'at')
if previous[1] and tonumber(previous[1]) > tonumber(percent) then percent = previous[1] end
if previous[2] and tonumber(previous[2]) > tonumber(at) then at = previous[2] end
redis.call('HSET', KEYS[1], 'percent', percent, 'at', at)
redis.call('EXPIRE', KEYS[1], 90)
return {percent, at}
`)
