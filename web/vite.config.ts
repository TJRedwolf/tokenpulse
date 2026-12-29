import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import fs from 'node:fs';
import path from 'node:path';

function demoSitePlugin(outDir: string): Plugin {
  return {
    name: 'tokenpulse-demo-site',
    transformIndexHtml(html) {
      return html
        .replace(/<title>TokenPulse<\/title>/, '<title>TokenPulse — Live Demo</title>')
        .replace(/\s*<link rel="manifest" href="\.?\/manifest\.json(?:\?[^"]*)?" \/>/, '')
        .replace(
          /href="\/(favicon\.ico|favicon\.svg|icon-192\.png|apple-touch-icon\.png)([^"]*)"/g,
          'href="./$1$2"'
        );
    },
    closeBundle() {
      const dir = path.resolve(import.meta.dirname, outDir);
      fs.writeFileSync(path.join(dir, '.nojekyll'), '');
      fs.rmSync(path.join(dir, 'manifest.json'), { force: true });
    },
  };
}

export default defineConfig(({ mode }) => {
  const isDemo = mode === 'demo';
  const demoOutDir = process.env.VITE_OUT_DIR || 'dist-demo';

  return {
    base: isDemo ? process.env.VITE_BASE_PATH || './' : '/',
    plugins: [react(), tailwindcss(), ...(isDemo ? [demoSitePlugin(demoOutDir)] : [])],
    define: isDemo
      ? {
          'import.meta.env.VITE_DEMO_MODE': JSON.stringify('true'),
        }
      : undefined,
    resolve: {
      alias: {
        '@': path.resolve(import.meta.dirname, './src'),
      },
    },
    server: {
      port: 5173,
      proxy: {
        '/u/': {
          target: 'http://127.0.0.1:8090',
          changeOrigin: true,
        },
        '/api': {
          target: 'http://127.0.0.1:8090',
          changeOrigin: true,
        },
        '/install.sh': {
          target: 'http://127.0.0.1:8090',
          changeOrigin: true,
        },
        '/install.ps1': {
          target: 'http://127.0.0.1:8090',
          changeOrigin: true,
        },
        '/downloads': {
          target: 'http://127.0.0.1:8090',
          changeOrigin: true,
        },
      },
    },
    build: {
      outDir: isDemo ? demoOutDir : 'dist',
      emptyOutDir: true,
      rollupOptions: {
        output: {
          manualChunks(id) {
            if (id.includes('node_modules/echarts') || id.includes('node_modules/zrender')) {
              return 'vendor-echarts';
            }
          },
        },
      },
    },
  };
});
