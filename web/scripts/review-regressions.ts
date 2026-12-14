import assert from 'node:assert/strict'
import { createDefaultDirectorProject, useDirectorStore } from '../src/director3d/editor/store/directorStore'
import { sampleCameraAtTime, sampleObjectAtTime, withCameraFollow } from '../src/director3d/editor/schema/timeline'
import { getDirectorObjectFocusTarget } from '../src/director3d/editor/schema/cameraTarget'
import { orderCanPay, orderPaymentCountdown, paymentClockOffset, paymentModes } from '../src/utils/billing-core'
import type { DirectorObject } from '../src/director3d/editor/schema/directorProject'

const values = new Map<string, string>()
const localStorage = {
  getItem: (key: string) => values.get(key) ?? null,
  setItem: (key: string, value: string) => values.set(key, value),
  removeItem: (key: string) => values.delete(key),
}
Object.assign(globalThis, { localStorage, window: { localStorage } })

const close = (actual: readonly number[], expected: readonly number[]) => {
  actual.forEach((value, i) => assert.ok(Math.abs(value - expected[i]) < 0.00001, `${actual} != ${expected}`))
}

for (const kind of ['character', 'prop'] as const) {
  for (const hasCamera of [true, false]) {
    const project = createDefaultDirectorProject()
    const subject: DirectorObject = {
      id: 'moving-subject', name: '移动主体', kind, visible: true, locked: false,
      geometryType: kind === 'prop' ? 'box' : undefined,
      transform: { position: [1, 0, 2], rotation: [0, 0, 0], scale: [1.2, 1.2, 1.2] },
    }
    project.objects.push(subject)
    if (!hasCamera) {
      project.cameras = []
      project.objects = [subject]
      project.activeCameraId = null
    }
    const store = useDirectorStore.getState()
    store.replaceProject(project)
    store.setTimelineTime(0)
    store.setPathToolActive(true)
    store.setPathDraft({ objectId: subject.id, from: [1, 0, 2], to: [6, 0, 8], duration: 5, motion: 'walk' })
    store.applyPathDraft()
    assert.equal(store.viewMode, 'camera')
    assert.equal(store.timelinePlaying, true)
    assert.equal(store.pathDraft, null)
    assert.ok(store.project.cameras.length)
    const camera = store.project.cameras.find((item) => item.id === store.project.activeCameraId)!
    const timeline = store.project.timeline!
    const subjectTrack = timeline.tracks.find((track) => track.kind === 'object' && track.targetId === subject.id)!
    const cameraTrack = timeline.tracks.find((track) => track.kind === 'camera' && track.targetId === camera.id)!
    assert.equal(cameraTrack.keyframes.length, subjectTrack.keyframes.length)
    const initial = sampleObjectAtTime(subject, timeline, 0)
    const initialCamera = sampleCameraAtTime(camera, timeline, 0)
    const offset = initialCamera.transform.position.map((value, i) => value - initial.transform.position[i])
    for (let frame = 0; frame <= 150; frame++) {
      const time = frame / 30
      const sampled = sampleObjectAtTime(subject, timeline, time)
      const shot = sampleCameraAtTime(camera, timeline, time)
      close(shot.target, getDirectorObjectFocusTarget(sampled))
      close(shot.transform.position, sampled.transform.position.map((value, i) => value + offset[i]))
    }
    store.saveLatestSnapshot()
    const before = JSON.stringify(store.project.timeline)
    useDirectorStore.setState({ project: createDefaultDirectorProject() })
    store.restoreLatestSnapshot()
    assert.equal(JSON.stringify(store.project.timeline), before)
    assert.equal(store.viewMode, 'camera')
    // Recording and live playback both use this persisted timeline sampler.
    close(sampleCameraAtTime(store.project.cameras.find((item) => item.id === camera.id)!, store.project.timeline, 2.5).target,
      sampleCameraAtTime(camera, timeline, 2.5).target)
  }
}

// Every turn in a multi-keyframe route must be present in the camera route too.
const curved = createDefaultDirectorProject()
const actor = curved.objects.find((object) => object.kind === 'character')!
curved.timeline = { duration: 8, tracks: [{ id: `object:${actor.id}`, kind: 'object', targetId: actor.id, name: actor.name,
  keyframes: [0, 1.4, 3.2, 8].map((time, i) => ({ id: `turn-${i}`, time,
    transform: { ...actor.transform, position: [i * 3, 0, (i % 2) * 4] } })),
}] }
const followed = withCameraFollow(curved.timeline, curved.cameras[0], actor, 0, 8)
assert.deepEqual(followed.tracks.find((track) => track.kind === 'camera')!.keyframes.map((frame) => frame.time), [0, 1.4, 3.2, 8])

const realNow = Date.now
try {
  let device = Date.parse('2026-12-12T12:00:00Z')
  Date.now = () => device
  const offset = paymentClockOffset('2026-12-12T11:40:00Z')
  const order = { status: 'pending', expires_at: '2026-12-12T12:10:00Z', paymentExpiresAt: '2026-12-12T11:55:00Z' }
  assert.equal(orderPaymentCountdown(order, Date.now() + offset), '15:00')
  assert.equal(orderCanPay(order, Date.now() + offset), true)
  device += 10 * 60_000
  // Opening the payment dialog later reuses the offset, not the old serverNow.
  assert.equal(orderPaymentCountdown(order, Date.now() + offset), '05:00')
  assert.equal(orderCanPay(order, Date.now() + offset), true)
  device += 5 * 60_000
  assert.equal(orderCanPay(order, Date.now() + offset), false)
  for (const mobile of [false, true]) {
    assert.equal(paymentModes([{ id: 'alipay', modes: ['native', 'wap', 'page'], sandbox: false }], { mobile })[0].mode, 'native')
  }
} finally {
  Date.now = realNow
}
console.log('PASS: path-follow frames, model routes, persistence, route turns, payment clock and Alipay QR mode')
