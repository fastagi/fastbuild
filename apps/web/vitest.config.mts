import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
import { resolve } from 'path'

export default defineConfig({
    plugins: [react()],
    test: {
        environment: 'happy-dom',
        // Node.js 25+ defines a global localStorage that is undefined without --localstorage-file and shadows the DOM environment's; the flag also exists on Node.js 22 and 24.
        execArgv: ['--no-experimental-webstorage'],
        globals: true,
        setupFiles: './src/test/setup.ts',
        alias: {
            '@': resolve(__dirname, './src'),
        },
        coverage: {
            reporter: ['text', 'json', 'html'],
            exclude: [
                'node_modules/',
                'src/test/setup.ts',
            ],
        },
    },
})
