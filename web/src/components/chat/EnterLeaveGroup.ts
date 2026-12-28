import {
  BaseTransitionPropsValidators,
  defineComponent,
  getCurrentInstance,
  getTransitionRawChildren,
  h,
  resolveTransitionHooks,
  setTransitionHooks,
  useTransitionState,
  type BaseTransitionProps,
} from 'vue'

/**
 * TransitionGroup without move handling: keyed children run the enter/leave hooks,
 * and an outgoing child stays in place until its leave calls done. TransitionGroup
 * probes for a move transition after every update (a clone plus a forced style
 * read), whether or not anything can move; a list that never animates moves only
 * pays for that. Hooks are JavaScript only (no CSS classes).
 */
export default defineComponent({
  name: 'EnterLeaveGroup',
  props: {
    ...BaseTransitionPropsValidators,
    tag: { type: String, default: 'div' },
    css: { type: Boolean, default: false },
  },
  setup(props, { slots }) {
    const instance = getCurrentInstance()
    const state = useTransitionState()
    return () => {
      const children = slots.default ? getTransitionRawChildren(slots.default()) : []
      if (instance) {
        for (const child of children)
          if (child.key != null)
            setTransitionHooks(
              child,
              resolveTransitionHooks(child, props as BaseTransitionProps, state, instance)
            )
      }
      return h(props.tag, null, children)
    }
  },
})
