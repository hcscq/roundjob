import path from 'node:path';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: {
      '@roundjob/console-shell': path.resolve(__dirname, '../../../web/packages/console-shell/src/index.ts'),
    },
    dedupe: ['react', 'react-dom', 'antd', '@ant-design/icons', 'dayjs'],
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
