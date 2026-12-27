import { computed, ref, watch, type Ref } from 'vue'
import { useAgentManagement } from './useAgentManagement'
import { useAgentStore } from '../stores/agentStore'
import type { Agent, CreateAgentRequest } from '../types'
import type { DraftConfig, PresetOverride, SaveTargetSnapshot, WorkMode } from '../sessionTypes'
import { t } from '@/shared/i18n'
import { getToolLabel } from '../sessionTypes'
import {
  SESSION_OVERRIDE_KEYS,
  applyOverrideToCreateRequest,
  baseFromDefaultConfig,
  baseFromSavedAgent,
  buildPatchRequest,
  buildPresetWireOverrides,
  cloneField,
  cloneOverride,
  equalsField,
  isOverrideEmpty,
  pruneOverrideAgainstBase,
  resolveDraft,
  sameOverride,
  setOverrideField,
  type OverrideValueMap,
  type SessionOverrideKey,
} from '../overrideSchema'
import {
  findRememberedModel,
  readRememberedSelection,
  writeRememberedSelection,
  type RememberedSelection,
} from '../rememberedSelection'
import type { Model, NativeAgentSelection, WireAgentSelection } from '@/shared/types'
import { findModelByRef } from '@/shared/lib/modelRef'
import {
  getImageCapabilities,
  isPureImageModel,
  outputsImage,
  sanitizeImageParams,
  supportsAgentTools,
  type ImageParams,
  type ModelCapabilityLike,
} from '@/shared/models/imageCapabilities'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import {
  BUILTIN_AGENT_PRESET_ID,
  BUILTIN_CHAT_PRESET_ID,
  sessionFromSelection,
} from '../selectionCodec'
import { readThinking } from '../thinking'
import { useBranchSelectionSync, type BindBranchOptions } from './useBranchSelectionSync'

export const TEMPORARY_ID = 'temporary'

export interface ModeSwitchResult {
  ok: boolean
  switchedModel?: Model
  reason?: 'no_agent_model'
}

export function willAgentSwitchAutoFallback(
  targetModel: ModelCapabilityLike | undefined,
  models: readonly ModelCapabilityLike[]
): boolean {
  return !!targetModel && !supportsAgentTools(targetModel) && models.some(supportsAgentTools)
}

const sameDraft = (a: DraftConfig, b: DraftConfig): boolean =>
  SESSION_OVERRIDE_KEYS.every((k) => equalsField(k, a[k] as never, b[k] as never))

function setMapEntry<T>(target: Ref<Record<string, T>>, key: string, value: T | undefined) {
  if (value !== undefined) {
    target.value = { ...target.value, [key]: value }
  } else if (key in target.value) {
    const rest = { ...target.value }
    delete rest[key]
    target.value = rest
  }
}

/**
 * The chat's Agent selector. `models` is the model list; `firstUsable` names the model a
 * conversation starts on when none is remembered (the first that can send now). There is
 * no default model: a saved Agent names its own.
 */
export function useAgentSession(
  models: Readonly<Ref<(Model & { catalogId?: string })[]>>,
  firstUsable: () => string
) {
  const management = useAgentManagement()
  const store = useAgentStore()
  const ready = ref(false)
  const loading = ref(true)
  const loadError = ref('')
  const mode = ref<WorkMode>('agent')
  const activeId = ref(TEMPORARY_ID)
  let sessionVersion = 0
  let remembered: RememberedSelection = readRememberedSelection()
  const imageParamsByModel = ref<Record<string, ImageParams>>({})
  const rememberedImageModel = ref<string>('')

  // Sparse working state: temporary keeps its chosen model separately from ability overrides;
  // saved presets store only whitelisted fields that differ from their live server definition.
  const temporaryModel = ref<string>('')
  const temporaryOverride = ref<PresetOverride>({})
  const overrides = ref<Record<string, PresetOverride>>({})
  const inFlightPatches = new Set<{ id: string; edits: Map<SessionOverrideKey, unknown> }>()
  let temporaryUntouched = true
  let lastSessionAgentModelId: string | undefined
  let sawAgents = store.loaded || store.agents.length > 0
  let lastResetSeq = store.resetSeq

  // A model ref from history or saved config may be a canonical key or server catalogId (mdl_...).
  const resolveModelKey = (id: string | undefined): string | undefined =>
    findModelByRef(models.value, id)?.id
  const findModel = (id: string) => models.value.find((m) => m.id === id)

  const findAgentModel = (): Model | undefined => {
    for (const id of [lastSessionAgentModelId, remembered.lastAgentModelId, firstUsable()]) {
      if (!id) continue
      const hit = findModel(id)
      if (hit && supportsAgentTools(hit)) return hit
    }
    return models.value.find(supportsAgentTools)
  }

  // The remembered model while the list still has it, else the first that can send.
  const startingModel = (forMode: WorkMode = remembered.mode) => {
    const candidate = findRememberedModel(remembered, models.value)?.id || firstUsable()
    if (forMode === 'agent') {
      const m = findModel(candidate)
      if (m && !supportsAgentTools(m)) return findAgentModel()?.id || candidate
    }
    return candidate
  }

  const isComposerPreset = (a: Agent) => a.mode !== 'chat'
  const findSaved = (id: string) => store.agents.find((a) => a.id === id && isComposerPreset(a))
  const temporaryBase = () => baseFromDefaultConfig(store.defaultConfig, temporaryModel.value)
  const savedBase = (a: Agent) => baseFromSavedAgent(a, firstUsable())

  // `selectedSaved` tracks the remembered Agent preset even while in Chat mode so SSE/list
  // refreshes keep `activeId` intact for returning to Agent; `activeSaved` is Agent-only so
  // Chat never reads or mutates saved preset prompts, overrides, or save targets.
  const selectedSaved = computed(() =>
    activeId.value === TEMPORARY_ID ? undefined : findSaved(activeId.value)
  )
  const activeSaved = computed(() => (mode.value === 'agent' ? selectedSaved.value : undefined))

  // Settings-only prompt derived live from the authoritative server record or defaults.
  // Saved presets never trim; Chat ignores saved presets and trims the default prompt to match what is sent.
  const activeInstruction = computed(
    () => activeSaved.value?.system_prompt ?? store.defaultConfig?.system_prompt ?? ''
  )
  const effectiveInstruction = computed(() =>
    mode.value === 'chat'
      ? (store.defaultConfig?.system_prompt ?? '').trim()
      : activeInstruction.value
  )

  const savedDraft = (saved: Agent): DraftConfig =>
    resolveDraft(savedBase(saved), overrides.value[saved.id])

  const currentDraft = (): DraftConfig =>
    activeSaved.value
      ? savedDraft(activeSaved.value)
      : resolveDraft(temporaryBase(), temporaryOverride.value)

  let quiet = false
  let touched = false
  function quietly(update: () => void) {
    const prev = quiet
    quiet = true
    try {
      update()
    } finally {
      quiet = prev
    }
  }

  function isModified(id: string): boolean {
    if (id === TEMPORARY_ID) {
      if (!store.defaultConfig) return !isOverrideEmpty(temporaryOverride.value)
      return !isOverrideEmpty(pruneOverrideAgainstBase(temporaryOverride.value, temporaryBase()))
    }
    const saved = findSaved(id)
    if (!saved) return false
    return !isOverrideEmpty(pruneOverrideAgainstBase(overrides.value[id], savedBase(saved)))
  }

  const modified = computed(
    () => mode.value === 'agent' && isModified(activeSaved.value?.id ?? TEMPORARY_ID)
  )

  const status = (id: string) =>
    id === TEMPORARY_ID
      ? isModified(id)
        ? t('chat.agent.statusModified')
        : t('chat.agent.statusDefault')
      : isModified(id)
        ? t('chat.agent.statusUnsaved')
        : t('chat.agent.statusSaved')

  const tools = computed(() =>
    store.registryTools.map((id) => ({
      id,
      ...getToolLabel(id),
    }))
  )

  const instances = computed(() => [
    {
      id: TEMPORARY_ID,
      name: t('chat.agent.temporaryName'),
      status: status(TEMPORARY_ID),
      model: temporaryModel.value,
    },
    ...store.agents.filter(isComposerPreset).map((a) => ({
      id: a.id,
      name: a.name,
      status: status(a.id),
      model: savedDraft(a).model,
    })),
  ])

  const pruneOverridesMap = (
    map: Record<string, PresetOverride>,
    keepUnknown = false
  ): { next: Record<string, PresetOverride>; changed: boolean } => {
    let changed = false
    const next: Record<string, PresetOverride> = {}
    for (const [id, ov] of Object.entries(map)) {
      if (id === TEMPORARY_ID) {
        changed = true
        continue
      }
      const saved = findSaved(id)
      const pruned = saved
        ? pruneOverrideAgainstBase(ov, savedBase(saved))
        : keepUnknown && !isOverrideEmpty(ov)
          ? cloneOverride(ov)
          : undefined
      if (pruned) {
        next[id] = pruned
        if (!sameOverride(ov, pruned)) changed = true
      } else {
        changed = true
      }
    }
    return { next, changed }
  }

  function remember() {
    const activeObj = findModel(currentDraft().model)
    const lastAgentModelId =
      mode.value === 'agent' && activeObj && supportsAgentTools(activeObj)
        ? activeObj.id
        : remembered.lastAgentModelId
    const cleanedParams: Record<string, ImageParams> = {}
    for (const [id, params] of Object.entries(imageParamsByModel.value)) {
      if (params && Object.keys(params).length > 0) cleanedParams[id] = { ...params }
    }
    // Skip pruning temporary overrides while defaultConfig is still loading (null) so
    // explicit clears like `tools: []` survive cold-start writes before defaults arrive.
    const cleanedTemp = store.defaultConfig
      ? pruneOverrideAgainstBase(temporaryOverride.value, temporaryBase())
      : isOverrideEmpty(temporaryOverride.value)
        ? undefined
        : cloneOverride(temporaryOverride.value)
    const { next: cleanedOverrides } = pruneOverridesMap(overrides.value, true)
    remembered = {
      mode: mode.value,
      agentId: activeId.value === TEMPORARY_ID ? undefined : activeId.value,
      modelId: temporaryModel.value,
      modelName: findModel(temporaryModel.value)?.name,
      ...(lastAgentModelId ? { lastAgentModelId } : {}),
      ...(rememberedImageModel.value ? { imageModelId: rememberedImageModel.value } : {}),
      ...(Object.keys(cleanedParams).length > 0 ? { imageParamsByModel: cleanedParams } : {}),
      ...(cleanedTemp ? { temporary: cleanedTemp } : {}),
      overrides: cleanedOverrides,
    }
    writeRememberedSelection(remembered)
  }

  let pendingServerWire: WireAgentSelection | undefined
  let pendingInactiveWire: WireAgentSelection | undefined
  let legacyFallbackCb: (() => void) | undefined

  function resolveImageModelCandidate(candidate: string): string {
    if (!candidate) return ''
    if (models.value.length === 0) return candidate
    const resolved = findModelByRef(models.value, candidate)
    return resolved && outputsImage(resolved) ? resolved.id : ''
  }

  function resolveTempImageModel(draftImageModel: string): string {
    const candidate =
      temporaryOverride.value.imageModel === ''
        ? ''
        : draftImageModel || rememberedImageModel.value || ''
    return resolveImageModelCandidate(candidate)
  }

  function sanitizedImageParams(
    modelId: string,
    activeModel: Model | undefined
  ): ImageParams | undefined {
    return outputsImage(activeModel)
      ? sanitizeImageParams(imageParamsByModel.value[modelId], getImageCapabilities(activeModel))
      : undefined
  }

  function presetSelection(saved: Agent): NativeAgentSelection {
    const config = savedDraft(saved)
    const activeModel = findModel(config.model)
    const pureImage = isPureImageModel(activeModel)
    const imageParams = sanitizedImageParams(config.model, activeModel)
    const ov = pruneOverrideAgainstBase(overrides.value[saved.id], savedBase(saved))
    const wireOverrides = buildPresetWireOverrides(config, ov, {
      pureImage,
      hasImageTool: config.tools.includes('image'),
    })
    return {
      kind: 'preset',
      presetId: saved.id,
      chat: false,
      overrides: wireOverrides,
      ...(imageParams ? { imageParams } : {}),
    }
  }

  function readInactiveAgentWire(): WireAgentSelection | undefined {
    if (mode.value !== 'chat') return undefined
    const saved = selectedSaved.value
    if (saved) return encodeAgentSelection(presetSelection(saved), false)
    const tempOv = store.defaultConfig
      ? pruneOverrideAgainstBase(temporaryOverride.value, temporaryBase())
      : temporaryOverride.value
    const hasAgentField =
      tempOv?.tools !== undefined ||
      tempOv?.skills !== undefined ||
      tempOv?.imageModel !== undefined ||
      !!rememberedImageModel.value ||
      (!!lastSessionAgentModelId && lastSessionAgentModelId !== temporaryModel.value)
    if (!hasAgentField) return undefined
    const tempDraft = resolveDraft(temporaryBase(), temporaryOverride.value)
    const agentModel = lastSessionAgentModelId || temporaryModel.value
    const effectiveTempImg = resolveTempImageModel(tempDraft.imageModel)
    return encodeAgentSelection(
      {
        kind: 'temporary',
        chat: false,
        ...(agentModel ? { model: agentModel } : {}),
        inline: {
          instructions: store.defaultConfig?.system_prompt ?? '',
          tools: [...tempDraft.tools],
          skills: [...tempDraft.skills],
        },
        ...(tempDraft.tools.includes('image') && effectiveTempImg
          ? { imageModel: effectiveTempImg }
          : {}),
      },
      false
    )
  }

  const branchSync = useBranchSelectionSync({
    getSessionVersion: () => sessionVersion,
    isTouched: () => touched,
    isReady: () => ready.value,
    readSettings: () => settings(),
    readInactiveAgentWire,
    applyServerWire: (wire, inactiveWire) => applyServerWire(wire, inactiveWire),
    onLegacyFallback: () => legacyFallbackCb?.(),
  })

  watch(
    () => store.acceptedRun,
    (ev) => {
      if (ev) branchSync.commitAccepted(ev.branch, ev.runId)
    },
    { flush: 'sync' }
  )

  function persistCurrentSelection() {
    if (branchSync.isBound()) branchSync.saveDraft()
    else remember()
  }

  function recordUserChange() {
    if (quiet) return
    touched = true
    pendingModel = undefined
    pendingServerWire = undefined
    pendingInactiveWire = undefined
    if (mode.value === 'agent') {
      const m = findModel(currentDraft().model)
      if (m && supportsAgentTools(m)) lastSessionAgentModelId = m.id
    }
    persistCurrentSelection()
  }

  function setPresetOverride(id: string, next: PresetOverride | undefined) {
    setMapEntry(overrides, id, next && !isOverrideEmpty(next) ? next : undefined)
  }

  function setField<K extends SessionOverrideKey>(key: K, value: OverrideValueMap[K]) {
    const saved = activeSaved.value
    if (!saved) {
      if (key === 'model') {
        if (!quiet) temporaryUntouched = false
        temporaryModel.value = value as string
      } else {
        temporaryOverride.value =
          setOverrideField(temporaryOverride.value, temporaryBase(), key, value) ?? {}
      }
      recordUserChange()
      return
    }
    setPresetOverride(
      saved.id,
      setOverrideField(overrides.value[saved.id], savedBase(saved), key, value)
    )
    for (const p of inFlightPatches) {
      if (p.id === saved.id) p.edits.set(key, cloneField(key, value))
    }
    recordUserChange()
  }

  // Read-only display draft with runtime-frozen arrays; mutations route through setField.
  const draft = computed<DraftConfig>(currentDraft)

  watch(
    () => [mode.value, activeId.value] as const,
    () => {
      recordUserChange()
    },
    { flush: 'sync' }
  )

  const currentImageParams = computed<ImageParams>({
    get: () => imageParamsByModel.value[draft.value.model] ?? {},
    set: (next) => setImageParams(draft.value.model, next),
  })

  function setImageParams(modelId: string, next: ImageParams) {
    if (!modelId) return
    const target = findModel(modelId)
    const sanitized = target
      ? sanitizeImageParams(next, getImageCapabilities(target))
      : Object.keys(next).length > 0
        ? { ...next }
        : undefined
    setMapEntry(imageParamsByModel, modelId, sanitized)
    if (!quiet) {
      touched = true
      persistCurrentSelection()
    }
  }

  const effectiveImageModel = computed(() =>
    activeSaved.value
      ? resolveImageModelCandidate(draft.value.imageModel)
      : resolveTempImageModel(draft.value.imageModel)
  )

  function setImageModel(modelId: string) {
    if (!activeSaved.value) rememberedImageModel.value = modelId
    setField('imageModel', modelId)
  }

  function switchMode(nextMode: WorkMode): ModeSwitchResult {
    if (nextMode === mode.value) return { ok: true }
    if (nextMode === 'chat') {
      const saved = activeSaved.value
      if (saved) {
        const current = savedDraft(saved)
        quietly(() => {
          if (current.model) {
            temporaryModel.value = current.model
            temporaryUntouched = false
          }
          temporaryOverride.value =
            setOverrideField(
              temporaryOverride.value,
              temporaryBase(),
              'thinking',
              current.thinking
            ) ?? {}
          mode.value = 'chat'
        })
        recordUserChange()
      } else {
        mode.value = 'chat'
      }
      return { ok: true }
    }
    const targetDraft = selectedSaved.value
      ? savedDraft(selectedSaved.value)
      : resolveDraft(temporaryBase(), temporaryOverride.value)
    const targetModel = findModel(targetDraft.model)
    if (!targetModel || supportsAgentTools(targetModel)) {
      mode.value = 'agent'
      return { ok: true }
    }
    const fallback = findAgentModel()
    if (!fallback) return { ok: false, reason: 'no_agent_model' }
    quietly(() => {
      mode.value = 'agent'
      setField('model', fallback.id)
    })
    recordUserChange()
    return { ok: true, switchedModel: fallback }
  }

  // A remembered preset can be chosen once the presets have loaded.
  let pendingAgent: string | undefined
  // A resumed conversation's model (key or catalogId) may wait for the catalog to load.
  let pendingModel: string | undefined

  function filterKnownSkills(names: readonly string[]): string[] {
    if (store.registrySkills.length === 0 && !ready.value) return [...names]
    return names.filter((name) => store.registrySkills.some((s) => s.name === name))
  }

  function hasUnresolvedModelRef(w: WireAgentSelection | undefined): boolean {
    if (!w) return false
    if (w.model && !resolveModelKey(w.model)) return true
    if (w.image_model && !resolveModelKey(w.image_model)) return true
    return false
  }

  function applyServerWire(wire: WireAgentSelection, inactiveWire?: WireAgentSelection) {
    const decodeCtx = {
      savedAgents: store.agents,
      agentsLoaded: store.loaded || store.agents.length > 0,
      defaultConfig: store.defaultConfig,
      resolveModelKey,
      firstUsable,
    }
    const decoded = sessionFromSelection(wire, decodeCtx)
    let inactivePending = false
    if (decoded.mode === 'chat' && inactiveWire) {
      const namedPreset =
        inactiveWire.preset_id &&
        inactiveWire.preset_id !== BUILTIN_CHAT_PRESET_ID &&
        inactiveWire.preset_id !== BUILTIN_AGENT_PRESET_ID
          ? inactiveWire.preset_id
          : undefined
      if (namedPreset && decodeCtx.agentsLoaded && !findSaved(namedPreset)) {
        // The stashed preset was deleted: drop it cleanly rather than leaking its overrides onto temporary.
      } else {
        const inact = sessionFromSelection(inactiveWire, decodeCtx)
        if (inact.pendingAgent) {
          decoded.pendingAgent = inact.pendingAgent
          inactivePending = true
        } else if (inact.activeId !== TEMPORARY_ID) {
          decoded.activeId = inact.activeId
          const saved = findSaved(inact.activeId)
          let ov = inact.presetOverride?.override
          if (saved && ov?.skills !== undefined) {
            ov = setOverrideField(ov, savedBase(saved), 'skills', filterKnownSkills(ov.skills))
          }
          decoded.presetOverride = { id: inact.activeId, override: ov }
        } else if (inact.mode === 'agent') {
          let mergedTemp: PresetOverride | undefined = decoded.temporaryOverride
          if (inact.temporaryOverride.tools !== undefined) {
            mergedTemp = setOverrideField(
              mergedTemp,
              temporaryBase(),
              'tools',
              inact.temporaryOverride.tools
            )
          }
          if (inact.temporaryOverride.skills !== undefined) {
            mergedTemp = setOverrideField(
              mergedTemp,
              temporaryBase(),
              'skills',
              filterKnownSkills(inact.temporaryOverride.skills)
            )
          }
          if (inact.temporaryOverride.imageModel !== undefined) {
            mergedTemp = setOverrideField(
              mergedTemp,
              temporaryBase(),
              'imageModel',
              inact.temporaryOverride.imageModel
            )
          }
          decoded.temporaryOverride = mergedTemp ?? {}
          if (inact.rememberedImageModel) decoded.rememberedImageModel = inact.rememberedImageModel
          const inactModel = inact.temporaryModel && findModel(inact.temporaryModel)
          if (inactModel && supportsAgentTools(inactModel)) {
            lastSessionAgentModelId = inactModel.id
          }
        }
      }
    }
    touched = false
    const needsPendingReplay =
      !!decoded.pendingAgent ||
      inactivePending ||
      hasUnresolvedModelRef(wire) ||
      hasUnresolvedModelRef(inactiveWire)
    pendingServerWire = needsPendingReplay ? wire : undefined
    pendingInactiveWire = needsPendingReplay ? inactiveWire : undefined
    pendingAgent = decoded.pendingAgent
    pendingModel = decoded.pendingModel
    quietly(() => {
      mode.value = decoded.mode
      activeId.value = decoded.activeId
      if (decoded.temporaryModel !== undefined) temporaryModel.value = decoded.temporaryModel
      temporaryUntouched = decoded.temporaryUntouched
      temporaryOverride.value = decoded.temporaryOverride
      overrides.value =
        decoded.presetOverride?.override && !isOverrideEmpty(decoded.presetOverride.override)
          ? { [decoded.presetOverride.id]: decoded.presetOverride.override }
          : {}
      rememberedImageModel.value = decoded.rememberedImageModel
      imageParamsByModel.value = decoded.imageParams
        ? { [decoded.imageParams.modelId]: decoded.imageParams.params }
        : {}
      if (decoded.mode === 'agent') {
        const activeM = findModel(currentDraft().model)
        if (activeM && supportsAgentTools(activeM)) lastSessionAgentModelId = activeM.id
      }
    })
  }

  function bindBranch(
    branchId: string | undefined,
    opts: BindBranchOptions & { onLegacyFallback?: () => void } = {}
  ) {
    legacyFallbackCb = opts.onLegacyFallback
    branchSync.bind(branchId, opts)
  }

  function beginCommit() {
    branchSync.beginCommit()
  }

  function commitAccepted(branch: string, runId: string) {
    branchSync.commitAccepted(branch, runId)
  }

  function applyPending() {
    if (pendingServerWire && !touched) {
      applyServerWire(pendingServerWire, pendingInactiveWire)
      return
    }
    const id = pendingAgent
    if (!id || touched || !findSaved(id)) return
    pendingAgent = undefined
    quietly(() => select(id))
  }

  function applyPendingModel() {
    if (!pendingModel || touched) return
    const key = resolveModelKey(pendingModel)
    if (!key) return
    pendingModel = undefined
    quietly(() => {
      setField('model', key)
      if (!activeSaved.value) temporaryUntouched = false
    })
  }

  function fallbackTemporaryForAgent(): Model | undefined {
    const current = findModel(temporaryModel.value)
    if (!current || supportsAgentTools(current)) return undefined
    const fallback = findAgentModel()
    if (!fallback) return undefined
    temporaryModel.value = fallback.id
    temporaryUntouched = false
    return fallback
  }

  function reconcileWithAgents() {
    if (store.resetSeq !== lastResetSeq) {
      lastResetSeq = store.resetSeq
      sawAgents = false
      return
    }
    if (store.loaded || store.agents.length > 0) sawAgents = true
    if (!sawAgents) return

    const { next: nextOverrides, changed } = pruneOverridesMap(overrides.value)
    let fellBack = false
    if (activeId.value !== TEMPORARY_ID && !selectedSaved.value) {
      fellBack = true
      quietly(() => {
        activeId.value = TEMPORARY_ID
        if (mode.value === 'agent') fallbackTemporaryForAgent()
      })
    }
    if (changed) overrides.value = nextOverrides

    if (touched) {
      if ((changed || fellBack) && !branchSync.isBound()) remember()
    } else {
      // Never leak a resumed historical conversation's mode/model into localStorage;
      // only reconcile remembered overrides and deleted remembered agentId.
      const { next: nextRememberedOverrides, changed: overridesChanged } = pruneOverridesMap(
        remembered.overrides
      )
      let rememberedChanged = overridesChanged
      let nextAgentId = remembered.agentId
      if (nextAgentId && !findSaved(nextAgentId)) {
        nextAgentId = undefined
        rememberedChanged = true
      }
      if (rememberedChanged) {
        remembered = { ...remembered, agentId: nextAgentId, overrides: nextRememberedOverrides }
        writeRememberedSelection(remembered)
      }
    }
    applyPending()
  }

  watch(() => [store.agents, store.loaded, store.resetSeq] as const, reconcileWithAgents)

  watch(
    () => [models.value, firstUsable(), store.defaultConfig] as const,
    () => {
      if (temporaryUntouched && !touched) {
        quietly(() => {
          temporaryModel.value = startingModel()
        })
      }
      if (store.defaultConfig) {
        const prunedTemp = pruneOverrideAgainstBase(temporaryOverride.value, temporaryBase()) ?? {}
        if (!sameOverride(temporaryOverride.value, prunedTemp)) {
          temporaryOverride.value = prunedTemp
        }
      }
      if (models.value.length > 0 && pendingServerWire && !touched) {
        applyServerWire(pendingServerWire, pendingInactiveWire)
      }
      applyPendingModel()
    },
    { deep: true }
  )

  function select(id: string): Model | undefined {
    if (id !== TEMPORARY_ID && !findSaved(id)) return undefined
    if (mode.value === 'agent' && id === TEMPORARY_ID) {
      let switched: Model | undefined
      quietly(() => {
        activeId.value = id
        switched = fallbackTemporaryForAgent()
      })
      recordUserChange()
      return switched
    }
    activeId.value = id
    return undefined
  }

  function resetCurrent() {
    if (!activeSaved.value) temporaryOverride.value = {}
    else setPresetOverride(activeSaved.value.id, undefined)
    recordUserChange()
  }

  // A conversation starts from what the user last chose.
  function newSession() {
    sessionVersion++
    branchSync.reset()
    legacyFallbackCb = undefined
    pendingServerWire = undefined
    pendingInactiveWire = undefined
    lastSessionAgentModelId = undefined
    remembered = readRememberedSelection()
    imageParamsByModel.value = { ...(remembered.imageParamsByModel ?? {}) }
    rememberedImageModel.value = remembered.imageModelId ?? ''
    touched = false
    pendingModel = undefined
    quietly(() => {
      overrides.value = { ...remembered.overrides }
      temporaryModel.value = startingModel()
      temporaryOverride.value = remembered.temporary ?? {}
      temporaryUntouched = true
      activeId.value = TEMPORARY_ID
      mode.value = remembered.mode
    })
    pendingAgent = remembered.agentId
    applyPending()
  }
  newSession()

  // Continue with what a previous turn used, unless the user has already chosen something for the
  // next one. Only the resumed model is applied; the rest of the preset stays live from server.
  // Historical Chat turns never bind a saved preset: their model lands in the temporary slot.
  function resume(last: { mode: WorkMode; agent?: string; model?: string }) {
    pendingAgent = undefined
    pendingModel = undefined
    if (touched) return
    quietly(() => {
      mode.value = last.mode
      select(
        last.mode === 'agent' && last.agent && findSaved(last.agent) ? last.agent : TEMPORARY_ID
      )
      const key = resolveModelKey(last.model)
      if (key) {
        setField('model', key)
        if (!activeSaved.value) temporaryUntouched = false
      } else if (last.model) {
        pendingModel = last.model
      }
    })
  }

  function captureSaveSnapshot(): SaveTargetSnapshot {
    const saved = activeSaved.value
    const current = draft.value
    if (saved) {
      const ov = pruneOverrideAgainstBase(overrides.value[saved.id], savedBase(saved))
      return {
        targetId: saved.id,
        baseVersion: saved.version,
        initialAction: isModified(saved.id) ? 'update' : 'new',
        initialName: saved.name,
        overrideSnapshot: cloneOverride(ov),
        draftSnapshot: current,
        instructionPreview: saved.system_prompt,
        baseDescription: saved.description,
        baseMode: saved.mode,
        ...(saved.memory_sections ? { baseMemorySections: [...saved.memory_sections] } : {}),
        ...(saved.envPolicy ? { baseEnvPolicy: saved.envPolicy } : {}),
      }
    }
    const tempOv = store.defaultConfig
      ? pruneOverrideAgainstBase(temporaryOverride.value, temporaryBase())
      : temporaryOverride.value
    return {
      targetId: null,
      baseVersion: null,
      initialAction: 'new',
      initialName: '',
      overrideSnapshot: cloneOverride(tempOv),
      draftSnapshot: current,
      instructionPreview: store.defaultConfig?.system_prompt ?? '',
    }
  }

  async function save(name: string, update: boolean, locked?: SaveTargetSnapshot): Promise<Agent> {
    const version = sessionVersion
    const snap = locked ?? captureSaveSnapshot()
    const trimmedName = name.trim()

    if (update) {
      if (!snap.targetId || snap.baseVersion === null) {
        throw new Error(t('chat.agent.notSavedCannotUpdate'))
      }
      if (!findSaved(snap.targetId)) {
        throw new Error(t('chat.agent.deletedCannotUpdate'))
      }
      const nextName = trimmedName !== snap.initialName ? trimmedName : undefined
      if (nextName === undefined && isOverrideEmpty(snap.overrideSnapshot)) {
        throw new Error(t('chat.agent.noChangesToSave'))
      }
      const patchReq = buildPatchRequest(snap.baseVersion, snap.overrideSnapshot, nextName)
      const patch = { id: snap.targetId, edits: new Map<SessionOverrideKey, unknown>() }
      inFlightPatches.add(patch)
      let agent: Agent
      try {
        agent = await management.patchAgent(snap.targetId, patchReq)
      } finally {
        inFlightPatches.delete(patch)
      }
      // Keep any newer edits made while the PATCH request was in flight (including reverting a
      // field back to the old baseline, which deleted its override key before the response landed).
      if (version === sessionVersion) {
        const current = overrides.value[agent.id]
        if (current || patch.edits.size > 0) {
          const remaining: PresetOverride = {}
          for (const key of SESSION_OVERRIDE_KEYS) {
            const val = patch.edits.has(key)
              ? patch.edits.get(key)
              : current?.[key] !== undefined &&
                  !(
                    snap.overrideSnapshot[key] !== undefined &&
                    equalsField(key, current[key] as never, snap.overrideSnapshot[key] as never)
                  )
                ? current[key]
                : undefined
            if (val !== undefined) {
              ;(remaining as Record<string, unknown>)[key] = cloneField(key, val as never)
            }
          }
          setPresetOverride(agent.id, pruneOverrideAgainstBase(remaining, savedBase(agent)))
        }
        if (activeId.value === snap.targetId) persistCurrentSelection()
      }
      return agent
    }

    const liveSaved = snap.targetId ? findSaved(snap.targetId) : undefined
    const baseImageModel = liveSaved ? liveSaved.image_model : snap.draftSnapshot.imageModel
    const baseSections = liveSaved ? liveSaved.memory_sections : snap.baseMemorySections
    const baseEnvPolicy = liveSaved ? liveSaved.envPolicy : snap.baseEnvPolicy
    const baseReq: CreateAgentRequest = {
      name: trimmedName,
      ...(snap.targetId
        ? {
            description: liveSaved?.description ?? snap.baseDescription,
            mode: liveSaved?.mode ?? snap.baseMode ?? 'agent',
            system_prompt: liveSaved?.system_prompt ?? snap.instructionPreview,
          }
        : { system_prompt: store.defaultConfig?.system_prompt ?? snap.instructionPreview }),
      model: liveSaved?.model || snap.draftSnapshot.model,
      ...(baseImageModel ? { image_model: baseImageModel } : {}),
      thinking: readThinking(liveSaved?.thinking ?? snap.draftSnapshot.thinking),
      tools: [...(liveSaved?.tools ?? snap.draftSnapshot.tools)],
      skills: [...(liveSaved?.skills ?? snap.draftSnapshot.skills)],
      ...(baseSections ? { memory_sections: [...baseSections] } : {}),
      ...(baseEnvPolicy ? { envPolicy: baseEnvPolicy } : {}),
    }
    const createReq = snap.targetId
      ? applyOverrideToCreateRequest(baseReq, snap.overrideSnapshot)
      : baseReq

    const agent = await management.addAgent(createReq)
    // Do not discard newer edits or disturb Chat mode if the user moved while save was in flight.
    if (version === sessionVersion && mode.value === 'agent') {
      const originId = snap.targetId ?? TEMPORARY_ID
      if (activeId.value === originId && sameDraft(draft.value, snap.draftSnapshot)) {
        quietly(() => {
          if (originId === TEMPORARY_ID) temporaryOverride.value = {}
          else setPresetOverride(originId, undefined)
          activeId.value = agent.id
        })
        persistCurrentSelection()
      }
    }
    return agent
  }

  function settings(): NativeAgentSelection {
    const saved = activeSaved.value
    if (saved) return presetSelection(saved)

    const config = draft.value
    const activeModel = findModel(config.model)
    const pureImage = isPureImageModel(activeModel)
    const imageParams = sanitizedImageParams(config.model, activeModel)

    const isChat = mode.value === 'chat'
    const instruction = effectiveInstruction.value
    const imageModel =
      !isChat && config.tools.includes('image') && effectiveImageModel.value
        ? effectiveImageModel.value
        : undefined
    return {
      kind: 'temporary',
      chat: isChat,
      ...(config.model ? { model: config.model } : {}),
      ...(pureImage ? {} : { thinking: config.thinking }),
      ...(isChat
        ? instruction
          ? { systemPrompt: instruction }
          : {}
        : {
            inline: {
              instructions: instruction,
              tools: [...config.tools],
              skills: [...config.skills],
            },
          }),
      ...(imageModel ? { imageModel } : {}),
      ...(imageParams ? { imageParams } : {}),
    }
  }

  async function load() {
    loading.value = true
    ready.value = false
    loadError.value = ''
    const results = await Promise.all([management.loadAgents(), management.loadRegistry()])
    ready.value = results.every(Boolean)
    loading.value = false
    if (!ready.value) loadError.value = t('chat.agent.configLoadFailed')
  }

  return {
    ready,
    loading,
    loadError,
    mode,
    draft,
    activeId,
    activeSaved,
    activeInstruction,
    effectiveInstruction,
    modified,
    instances,
    tools,
    imageParamsByModel,
    currentImageParams,
    setImageParams,
    effectiveImageModel,
    setImageModel,
    setField,
    switchMode,
    select,
    captureSaveSnapshot,
    save,
    resetCurrent,
    newSession,
    resume,
    bindBranch,
    beginCommit,
    commitAccepted,
    settings,
    currentName: computed(() => activeSaved.value?.name || t('chat.agent.temporaryName')),
    skills: computed(() => store.registrySkills),
    load,
  }
}
