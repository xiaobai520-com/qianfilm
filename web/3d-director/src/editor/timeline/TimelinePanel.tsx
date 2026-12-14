import { ChevronDown, Pause, Play, Plus, Trash2 } from "lucide-react";
import { useEffect } from "react";
import { MANNEQUIN_POSE_PRESETS } from "../presets/mannequinPosePresets";
import { findTimelineTrack, formatTimelineTime } from "../schema/timeline";
import type { PosePresetId } from "../schema/poseSchema";
import { useDirectorStore } from "../store/directorStore";

/**
 * 播放模式时间轴。
 *
 * 每一行是一个角色/道具或机位；点「＋」把当前秒的变换存成关键帧，
 * 播放时 SceneRoot / DirectorCanvas 会按时间插值位置、旋转和机位视角。
 * 角色关键帧还带姿势（站立/行走/挥手…），所以「第几秒做什么动作」可以直接排。
 */
export function TimelinePanel() {
  const open = useDirectorStore((state) => state.timelineOpen);
  const time = useDirectorStore((state) => state.timelineTime);
  const playing = useDirectorStore((state) => state.timelinePlaying);
  const timeline = useDirectorStore((state) => state.project.timeline);
  const objects = useDirectorStore((state) => state.project.objects);
  const cameras = useDirectorStore((state) => state.project.cameras);
  const setTimelineOpen = useDirectorStore((state) => state.setTimelineOpen);
  const setTimelineTime = useDirectorStore((state) => state.setTimelineTime);
  const setTimelinePlaying = useDirectorStore((state) => state.setTimelinePlaying);
  const setTimelineDuration = useDirectorStore((state) => state.setTimelineDuration);
  const addTimelineKeyframe = useDirectorStore((state) => state.addTimelineKeyframe);
  const removeTimelineKeyframe = useDirectorStore((state) => state.removeTimelineKeyframe);
  const clearTimelineTrack = useDirectorStore((state) => state.clearTimelineTrack);
  const applyPosePreset = useDirectorStore((state) => state.applyPosePreset);

  const duration = Math.max(1, Number(timeline?.duration) || 10);

  useEffect(() => {
    if (!open || !playing) return;
    let raf = 0;
    let last = performance.now();
    let lastEmit = 0;
    const tick = (now: number) => {
      const elapsed = now - last;
      last = now;
      if (now - lastEmit >= 33) {
        lastEmit = now;
        const state = useDirectorStore.getState();
        const limit = Math.max(1, Number(state.project.timeline?.duration) || 10);
        const next = state.timelineTime + elapsed / 1000;
        if (next >= limit) {
          state.setTimelineTime(limit);
          state.setTimelinePlaying(false);
          return;
        }
        state.setTimelineTime(next);
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [open, playing]);

  if (!open) return null;

  const rows = [
    ...objects
      .filter((item) => item.kind !== "camera")
      .map((item) => ({
        kind: "object" as const,
        id: item.id,
        name: item.name,
        subtitle: item.kind === "character" ? "角色" : "物体",
        object: item,
      })),
    ...cameras.map((item) => ({
      kind: "camera" as const,
      id: item.id,
      name: item.name,
      subtitle: "机位",
      object: undefined,
    })),
  ];

  function togglePlay() {
    if (playing) {
      setTimelinePlaying(false);
      return;
    }
    if (time >= duration - 0.01) setTimelineTime(0);
    setTimelinePlaying(true);
  }

  function seekFromEvent(event: React.MouseEvent<HTMLDivElement>) {
    const rect = event.currentTarget.getBoundingClientRect();
    const ratio = Math.max(0, Math.min(1, (event.clientX - rect.left) / Math.max(1, rect.width)));
    setTimelineTime(ratio * duration);
  }

  const tickStep = duration <= 10 ? 1 : duration <= 30 ? 5 : 10;
  const ticks: number[] = [];
  for (let value = 0; value <= duration + 0.001; value += tickStep) ticks.push(Number(value.toFixed(2)));

  return (
    <section className="director-timeline" aria-label="播放模式时间轴" data-director-timeline>
      <header className="director-timeline-head">
        <span className="director-timeline-title">
          <Play aria-hidden="true" size={14} strokeWidth={1.9} />
          <strong>播放模式</strong>
          <small>关键帧控制动作与机位</small>
        </span>
        <button type="button" className="director-timeline-play" aria-label={playing ? "暂停" : "播放"} onClick={togglePlay}>
          {playing ? <Pause size={14} strokeWidth={2} /> : <Play size={14} strokeWidth={2} />}
        </button>
        <span className="director-timeline-clock">{formatTimelineTime(time)} / {formatTimelineTime(duration)}</span>
        <label className="director-timeline-duration">
          时长
          <input
            type="number"
            min={1}
            max={120}
            step={1}
            value={duration}
            onChange={(event) => setTimelineDuration(Number(event.target.value))}
          />
          s
        </label>
        <button type="button" className="director-timeline-close" aria-label="收起时间轴" onClick={() => setTimelineOpen(false)}>
          <ChevronDown size={15} strokeWidth={2} />
        </button>
      </header>

      <input
        className="director-timeline-scrub"
        type="range"
        min={0}
        max={duration}
        step={0.05}
        value={time}
        aria-label="时间轴播放头"
        onChange={(event) => setTimelineTime(Number(event.target.value))}
      />

      <div className="director-timeline-body">
        <div className="director-timeline-ruler">
          {ticks.map((value) => (
            <span key={value} style={{ left: `${(value / duration) * 100}%` }}>
              {value}s
            </span>
          ))}
        </div>

        <div className="director-timeline-rows">
          {rows.map((row) => {
            const track = findTimelineTrack(timeline, row.kind, row.id);
            return (
              <div key={`${row.kind}-${row.id}`} className="director-timeline-row">
                <div className="director-timeline-name" title={`${row.name} · ${row.subtitle}`}>
                  <span className="director-timeline-kind">{row.subtitle}</span>
                  <b>{row.name}</b>
                  {row.kind === "object" && row.object?.kind === "character" ? (
                    <select
                      className="director-timeline-action"
                      title="选一个动作，会在当前秒自动加关键帧"
                      aria-label={`${row.name} 的动作`}
                      value={row.object.characterRig?.posePresetId || "stand"}
                      onChange={(event) => {
                        applyPosePreset(row.id, event.target.value as PosePresetId);
                        addTimelineKeyframe("object", row.id);
                      }}
                    >
                      {MANNEQUIN_POSE_PRESETS.map((preset) => (
                        <option key={preset.id} value={preset.id}>
                          {preset.label}
                        </option>
                      ))}
                    </select>
                  ) : null}
                  <span className="director-timeline-row-actions">
                    <button
                      type="button"
                      title="在当前秒添加关键帧"
                      aria-label={`给 ${row.name} 添加关键帧`}
                      onClick={() => addTimelineKeyframe(row.kind, row.id)}
                    >
                      <Plus size={12} strokeWidth={2.2} />
                    </button>
                    {track ? (
                      <button
                        type="button"
                        title="清空这条轨"
                        aria-label={`清空 ${row.name} 的时间轴`}
                        onClick={() => clearTimelineTrack(row.kind, row.id)}
                      >
                        <Trash2 size={11} strokeWidth={2} />
                      </button>
                    ) : null}
                  </span>
                </div>
                <div
                  className="director-timeline-track"
                  onClick={seekFromEvent}
                  title="点击定位播放头"
                >
                  <span className="director-timeline-playhead" style={{ left: `${(time / duration) * 100}%` }} />
                  {(track?.keyframes ?? []).map((keyframe) => {
                    const pose = keyframe.posePresetId
                      ? MANNEQUIN_POSE_PRESETS.find((item) => item.id === keyframe.posePresetId)?.label
                      : "";
                    return (
                      <button
                        key={keyframe.id}
                        type="button"
                        className="director-timeline-keyframe"
                        style={{ left: `${(keyframe.time / duration) * 100}%` }}
                        title={`${keyframe.time.toFixed(1)}s${pose ? ` · ${pose}` : ""}（点击定位，右键删除）`}
                        aria-label={`${row.name} ${keyframe.time.toFixed(1)} 秒关键帧`}
                        onClick={(event) => {
                          event.stopPropagation();
                          setTimelineTime(keyframe.time);
                        }}
                        onContextMenu={(event) => {
                          event.preventDefault();
                          event.stopPropagation();
                          removeTimelineKeyframe(row.kind, row.id, keyframe.id);
                        }}
                      >
                        ◆
                      </button>
                    );
                  })}
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </section>
  );
}