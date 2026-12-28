import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The console scales with large screens through the root font size (see the top
// of styles.css). Sizes stay written in px there and are emitted as rem;
// hairlines (up to 1px), media queries and uppercase PX are left alone.
const pxToRem = {
  postcssPlugin: 'px-to-rem',
  Declaration(decl: { value: string }) {
    const value = decl.value.replace(/(?<![\w.])(\d*\.?\d+)px\b/g, (px, n) => Number(n) > 1 ? `${Number(n) / 16}rem` : px)
    if (value !== decl.value) decl.value = value
  },
}

export default defineConfig({
  plugins: [react()],
  css: { postcss: { plugins: [pxToRem] } },
  build: {
    // 相对项目根（ui/）解析，避免引入 Node API（CI 无 @types/node 会挂 tsc）
    outDir: '../web/dist',
    emptyOutDir: true,
  },
  server: {
    port: 5173,
    // skills/bce/SKILL.md 位于仓库根（ui/ 之外），SkillPage 以 ?raw 导入作为唯一
    // 来源；dev server 默认只放行 ui/，需把上级目录加入白名单（build 不受限）
    fs: { allow: ['..'] },
    proxy: {
      '/api': 'http://localhost:18181',
      '/health': 'http://localhost:18181',
    },
  },
})
