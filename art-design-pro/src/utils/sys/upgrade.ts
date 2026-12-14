/**
 * 千影运营后台：模板自带的版本升级提示已移除。
 *
 * 原来会读 mock 的变更日志、按版本清 localStorage 并弹通知；
 * 后台没有更新日志页面，也不需要迁移旧版本数据，保留同名导出即可。
 */

/** 应用启动时调用；空实现。 */
export async function systemUpgrade(): Promise<void> {
  /* no-op */
}
