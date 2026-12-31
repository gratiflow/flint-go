import { defineComponent, h } from 'vue'
import { router } from '@inertiajs/vue3'

window.reloadForm = () => new Promise(resolve => router.reload({ onFinish: () => resolve() }))

export default defineComponent({
  props: ['label', 'begin'],
  setup(props) {
    return () => h('button', { type: 'button', onClick: () => { window.insertion = props.begin() } }, 'Stage ' + props.label)
  },
})
