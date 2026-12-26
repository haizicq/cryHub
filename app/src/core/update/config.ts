/**
 * 兼容架构文档约定路径：更新配置实际维护在 app/src/config/update.ts（移动端 Android 独立配置 android.repo / android.token）。
 * 想改仓库/令牌请改 app/src/config/update.ts 或构建环境变量
 * VITE_CRYHUB_UPDATE_ANDROID_REPO / VITE_CRYHUB_UPDATE_ANDROID_TOKEN。
 * PC 端 Windows / macOS 配置见 client/internal/service/update_config.go。
 */
import { UPDATE_CONFIG } from '../../config/update';

/** Android 更新仓库（owner/repo 或完整链接）；空串表示未配置。 */
export const UPDATE_GITEE_REPO = UPDATE_CONFIG.android.repo;
/** Android 可选只读私人令牌；公开仓库建议留空。 */
export const UPDATE_GITEE_TOKEN = UPDATE_CONFIG.android.token;
export { UPDATE_CONFIG } from '../../config/update';
export type { UpdateConfig } from '../../config/update';
