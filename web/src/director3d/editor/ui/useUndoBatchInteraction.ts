import { onBeforeUnmount, ref } from 'vue'
import { useDirectorStore } from '../store/directorStore'

/**
 * 对应 React 的 useUndoBatchInteraction：一次连续拖动 / 输入只算一步撤销。
 */
export function useUndoBatchInteraction() {
  const beginUndoBatch = useDirectorStore((state) => state.beginUndoBatch)
  const endUndoBatch = useDirectorStore((state) => state.endUndoBatch)
  const active = ref(false)

  function beginInteraction() {
    if (active.value) return
    active.value = true
    beginUndoBatch()
  }

  function endInteraction() {
    if (!active.value) return
    active.value = false
    endUndoBatch()
  }

  onBeforeUnmount(endInteraction)

  return { beginInteraction, endInteraction }
}