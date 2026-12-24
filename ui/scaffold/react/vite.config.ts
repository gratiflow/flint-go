import { defineConfig } from 'vite'
import { flintBuild } from '@gratiflow/flint-react/build'
// Optional: uncomment after installing @tailwindcss/vite
// import tailwindcss from '@tailwindcss/vite'

export default defineConfig(() => flintBuild('react', {
  pagesDir: './pages',
  fieldsDir: './fields',
  cellsDir: './cells',
  widgetsDir: './widgets',
  // plugins: [tailwindcss()],
}))
