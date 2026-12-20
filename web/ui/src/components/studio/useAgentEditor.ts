// The Agent editor's form: what is being edited, what the catalog offers,
// what may be saved. Everything here is state and rules — the dialog and its
// sections only draw it — and it moved out of AgentEditorDialog.vue as it was.
import { useI18n } from "vue-i18n";
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from "vue";
import { AVATAR_COLORS } from "@/components/AgentAvatar.vue";
import { builtinToolDescription } from '@/agent/builtinToolCopy';
import { skillDisplayName, skillSummary } from '@/agent/skillDisplay';
import { platformApi } from '@/api/platform';
import { appendGeneratedStarters, starterGenerationInput } from '@/agent/starterGeneration';
import { isRuntimeSkillID, skillChoices, skillStateLabel } from '@/agent/skillSelection';
import { legacyShortcutManagementNames } from '@/agent/shortcutToolNames';
import { groupBaseTools, setToolGroup, toolGroupState, type ToolGroupId } from '@/agent/toolGroups';
import { boundNativeSkills, boundSkillState, canToggleNativeTool, defaultNativeTools, inheritedNativeTools, linkedNativeTools, nativeToolSkill, requiredBuiltinSkill, setSkillToolBinding, toggleSkillToolBinding } from '@/agent/skillToolBindings';
import type {
  AgentTemplate,
  PlatformAgent,
  PlatformAgentInput,
  PlatformCapabilities,
  PlatformModel,
  SkillSelection,
  SkillSelectionPlan,
} from "@/agent/platformTypes";
import {
  AGENT_FORM_LIMITS,
  emptyStarters,
  normalizeStarter,
  padStarters,
  roleForEditor,
  starterToWire,
  buildAgentInput,
  defaultModelId,
  fallbackFor,
  initialCapabilities,
  initialCreateSkills,
  toggleId,
  toggleModelSelection,
  toolsetWarning,
  unavailableSelected,
  validateAgentForm,
  withTemplate,
  type AgentFormState,
} from "@/agent/studioPresentation";
import type { Ref, UnwrapNestedRefs } from "vue";

export interface AgentEditorProps {
  models: PlatformModel[];
  /** Workspace starting points, curated server-side and passed down; the
   *  blank start is not among them — it is the dialog itself. */
  templates: AgentTemplate[];
  /** Skill + MCP catalog; null while loading or after a failed fetch. */
  capabilities: PlatformCapabilities | null;
  capabilitiesLoading?: boolean;
  /** Catalog failure from the last fetch, shown with an in-dialog retry. */
  capabilitiesError?: string;
  saving: boolean;
  /** Server-side failure from the last submit, shown inside the dialog. */
  error: string;
  /** Templates are the operator's to curate: an ordinary account starts
   *  from them but neither saves nor deletes them. */
  templatesReadOnly?: boolean;
}

export type AgentEditorEvents = {
  create: [input: PlatformAgentInput, enterChat: boolean];
  update: [id: string, input: PlatformAgentInput, revision: number];
  createTemplate: [input: Omit<AgentTemplate, "id">];
  removeTemplate: [id: string];
  dismissError: [];
  retryCapabilities: [];
  closed: [];
};
export type AgentEditorEmit = <K extends keyof AgentEditorEvents>(event: K, ...args: AgentEditorEvents[K]) => void;

/** Skill/MCP rows share one shape so both groups render identically:
 *  selectable id, label, meta line, whether a new check is allowed, and
 *  whether this one is a stale retained id. */
export interface CapRow {
  id: string;
  name: string;
  desc: string;
  meta: string;
  selected: boolean;
  /** Cannot gain a new selection (unavailable model / disabled server). */
  locked: boolean;
  /** Selected but absent from the catalog — removable, not re-checkable. */
  stale: boolean;
  /** The server itself is disabled — shown as a badge, not just meta text. */
  disabled: boolean;
  /** System built-in skill: permanently checked, not a grant to decide. */
  builtin: boolean;
  associatedSkill?: string;
  nativeTools?: string[];
  mixed?: boolean;
}

/** The elements of the dialog the form reaches for: to open it and to put focus in it. */
export interface AgentEditorElements {
  dlg: Ref<HTMLDialogElement | null>;
  nameInput: Ref<HTMLInputElement | null>;
}

/** The editor as the dialog's sections read it: one reactive object, refs unwrapped. */
export type AgentEditor = UnwrapNestedRefs<ReturnType<typeof useAgentEditor>>;

export function useAgentEditor(props: AgentEditorProps, emit: AgentEditorEmit, elements: AgentEditorElements) {
  const { t: tr } = useI18n();
  const { dlg, nameInput } = elements;


  const mode = ref<"create" | "edit">("create");
  const editingId = ref<string | null>(null);
  const attemptedSubmit = ref(false);
  const confirmDiscard = ref(false);
  const closing = ref(false);
  /** Which template filled the current draft; null is the blank start. */
  const templateId = ref<string | null>(null);

  /** A template captures the draft's identity and starters — never its
   *  capability grants, matching what applying one refills. */
  function saveTemplate(name: string) {
    if (!name.trim() || errors.value.instructions || props.saving) return;
    emit("createTemplate", {
      name: name.trim(),
      description: draft.value.description.trim(),
      instructions: form.instructions.trim(),
      icon: form.icon,
      color: form.color,
      category: form.category,
      starters: form.starters
        .filter((s) => s.prompt.trim())
        .map(starterToWire),
    });
  }

  function addStarter() {
    form.starters.push({ title: "", label: "", icon: "", prompt: "" });
  }

  function removeStarter(i: number) {
    form.starters.splice(i, 1);
    while (form.starters.length < 3) form.starters.push({ title: "", label: "", icon: "", prompt: "" });
  }

  function removeTemplate(id: string) {
    if (props.saving) return;
    // Deselect first: a failed delete leaves the template, but the draft it
    // filled stays untouched either way.
    if (templateId.value === id) templateId.value = null;
    emit("removeTemplate", id);
  }

  /** Whether the editing Agent's capability selection was applied from the
   *  (possibly still loading) catalog. */
  const capsApplied = ref(false);
  const capabilityEdited = reactive({ skills: false, mcp: false, tools: false });

  const form = reactive<AgentFormState>({
    name: "",
    description: "",
    instructions: "",
    model: "",
    models: [],
    fallbackModel: "",
    skills: [],
    mcpServers: [],
    tools: [],
    skillToolBindings: undefined,
    skillsInherited: false,
    mcpInherited: false,
    toolsInherited: true,
    color: AVATAR_COLORS[0] as string,
    icon: "spark",
    category: "general",
    starters: emptyStarters(),
  });

  const initialRole = ref("");
  const roleLength = computed(() => Array.from(form.instructions.trim()).length);
  const draft = computed(() => {
    // Retain previously public copy until the user removes it from the role.
    // A legacy summary that could not fit in the editor stays independent.
    const removedSummary = initialRole.value.includes(form.description) && !form.instructions.includes(form.description);
    return { ...form, description: !form.instructions.trim() || removedSummary ? "" : form.description };
  });

  /** The form as it was when the dialog opened, for the dirty check. */
  let baseline = "";
  const snapshot = () => JSON.stringify(form);
  const isDirty = computed(() => snapshot() !== baseline);

  const errors = computed(() => validateAgentForm(draft.value));
  const isValid = computed(() => Object.keys(errors.value).length === 0);
  const showErr = (key: string) => (attemptedSubmit.value ? errors.value[key] : undefined);

  const platformWorkflowToolNames = new Set([
    "workflow_discover", "workflow_read", "workflow_validate", "workflow_edit",
    "workflow_test", "workflow_run", "workflow_publish",
  ]);
  // Never offer retired platform management capabilities as Agent grants, even
  // when a retained catalog still contains obsolete names.
  const agentCapabilities = computed(() => {
    const catalog = props.capabilities;
    if (!catalog) return null;
    return {
      ...catalog,
      builtin_tools: catalog.builtin_tools?.filter(tool => !platformWorkflowToolNames.has(tool.name)),
      skills: catalog.skills.filter(skill => skill.name !== "workflow-authoring"),
    };
  });

  /** Capability catalogs must be present before a save: the editor always
   *  sends explicit arrays, so an unknown catalog could silently drop a
   *  legacy Agent's inheritance. */
  const capabilitiesReady = computed(
    () => !!agentCapabilities.value && !props.capabilitiesLoading && !props.capabilitiesError,
  );
  const skillSelection = computed<SkillSelection>(() => ({ skill_ids: form.skills.filter(isRuntimeSkillID) }));
  const runtimeSkillMode = computed(() => skillSelection.value.skill_ids.length > 0);
  const runtimeSkillValidation = ref<{ pending: boolean; error: string; plan: SkillSelectionPlan | null }>({ pending: false, error: '', plan: null });
  const canSubmit = computed(() => isValid.value && capabilitiesReady.value && !!props.models.length && (!runtimeSkillMode.value || (!runtimeSkillValidation.value.pending && !runtimeSkillValidation.value.error && !!runtimeSkillValidation.value.plan)));
  const canPublish = computed(() => canSubmit.value && (!runtimeSkillMode.value || !!runtimeSkillValidation.value.plan?.ready));

  const generationCount = ref(3);
  const generating = ref(false);
  const generationError = ref('');
  const generationMessage = ref('');
  // The card list has no total cap; the count is bounded per generation batch
  // (the server's studioGenerateStarterLimit).
  const generationMax = AGENT_FORM_LIMITS.starterGenerationBatch;
  const generationReason = computed(() => {
    if (errors.value.instructions) return errors.value.instructions;
    if (!form.models.length || !form.model || !form.models.includes(form.model)) return tr('agentEditor.starters.status.noModel');
    if (!props.models.some(model => model.id === form.model && model.available)) return tr('agentEditor.starters.status.modelUnavailable');
    if (form.models.some(id => !props.models.some(model => model.id === id && model.available))) return tr('agentEditor.starters.status.someUnavailable');
    if (!form.name.trim() && !form.instructions.trim()) return tr('agentEditor.starters.status.needRole');
    if (!capabilitiesReady.value) return tr('agentEditor.starters.status.waiting');
    if (!Number.isInteger(generationCount.value) || generationCount.value < 1 || generationCount.value > generationMax) return tr('studioManagement.text019', { value0: generationMax });
    return '';
  });
  const canGenerate = computed(() => !generationReason.value && !generating.value && !props.saving);
  const generationContext = computed(() => JSON.stringify({
    input: starterGenerationInput(draft.value, generationCount.value, editingId.value), starters: form.starters,
    modelAvailable: props.models.find(model => model.id === form.model)?.available,
    catalog: agentCapabilities.value,
  }));
  let generationEpoch = 0;
  let generationController: AbortController | null = null;
  function cancelGeneration(message = tr('agentEditor.starters.status.cancelled')) {
    generationEpoch++;
    generationController?.abort();
    generationController = null;
    generating.value = false;
    generationError.value = '';
    generationMessage.value = message;
  }
  watch(generationContext, () => {
    if (generating.value) cancelGeneration(tr('agentEditor.starters.status.changed'));
  }, { flush: 'sync' });
  async function generateStarters() {
    if (!canGenerate.value) return;
    const epoch = ++generationEpoch;
    const context = generationContext.value;
    const controller = new AbortController();
    generationController = controller;
    generating.value = true;
    generationError.value = '';
    generationMessage.value = '';
    try {
      const result = await platformApi.generateStarters(starterGenerationInput(draft.value, generationCount.value, editingId.value), controller.signal);
      if (epoch !== generationEpoch || controller.signal.aborted || context !== generationContext.value) return;
      const merged = appendGeneratedStarters(form.starters, result.starters);
      generating.value = false;
      generationController = null;
      form.starters = merged.starters;
      generationMessage.value = tr('agentEditor.starters.status.added', { count: merged.added }, merged.added);
    } catch (error) {
      if (epoch !== generationEpoch || controller.signal.aborted) return;
      generationError.value = error instanceof Error ? error.message : tr('agentEditor.starters.status.failed');
    } finally {
      if (epoch === generationEpoch) {
        generating.value = false;
        generationController = null;
      }
    }
  }
  onBeforeUnmount(() => cancelGeneration(''));

  function formInput(status: 'ready' | 'draft'): PlatformAgentInput {
    return buildAgentInput(draft.value, status);
  }

  /** Model rows: the available catalog, plus unavailable ids the saved Agent
   *  still selects — retained, visible, removable; never silently dropped. */
  const modelRows = computed(() => {
    const known = new Set(props.models.map((m) => m.id));
    const rows = props.models.map((m) => ({
      id: m.id,
      provider: m.provider,
      available: m.available,
      selected: form.models.includes(m.id),
      locked: !m.available && !form.models.includes(m.id),
    }));
    const stale = unavailableSelected(form.models, [...known]).map((id) => ({
      id,
      provider: "",
      available: false,
      selected: true,
      locked: false,
    }));
    return [...rows, ...stale];
  });


  /** Required guides remain fixed; capability Skills are deliberately selectable. */
  const builtinSkillIds = computed(() =>
    (agentCapabilities.value?.skills ?? []).filter(requiredBuiltinSkill).map((s) => s.id),
  );
  const linkedSkills = computed(() => boundNativeSkills(agentCapabilities.value));

  /** The native-tool rows: the catalog's fixed set, protected entries always
   *  checked and locked — they are infrastructure, not a grant to decide. */
  const allToolRows = computed<CapRow[]>(() => {
    // edit comes with write: the server grants it to any Agent that may write (tools.BuiltinSelected).
    const withWrite = (name: string) => name === "edit" && form.tools.includes("write");
    const rows: CapRow[] = (agentCapabilities.value?.builtin_tools ?? []).map((t) => ({
      id: t.name,
      name: t.name,
      desc: builtinToolDescription(t.name, t.description),
      meta: nativeToolSkill(t.name, agentCapabilities.value) ? tr('studioManagement.text024', { value0: nativeToolSkill(t.name, agentCapabilities.value) }) : t.protected ? tr('studioManagement.text025') : withWrite(t.name) ? tr('studioManagement.editWithWrite') : t.read_only ? tr('studioManagement.text026') : "",
      selected: !!t.protected || form.tools.includes(t.name) || withWrite(t.name),
      locked: !canToggleNativeTool(t, agentCapabilities.value) || withWrite(t.name),
      stale: false,
      disabled: false,
      builtin: false,
      associatedSkill: nativeToolSkill(t.name, agentCapabilities.value),
    }));
    for (const skill of linkedSkills.value) {
      for (const name of skill.legacy_native_tools ?? []) {
        if (!form.tools.includes(name)) continue;
        rows.push({ id: name, name, desc: tr('studioManagement.text027'), meta: tr('studioManagement.text028', { value0: skill.name }), selected: true, locked: true, stale: true, disabled: false, builtin: false, associatedSkill: skill.name });
      }
    }
    const legacy = legacyShortcutManagementNames.filter(name => form.tools.includes(name));
    if (legacy.length && !form.tools.includes("shortcut_manage")) {
      const labels: Record<string, string> = { shortcut_create: tr('studioManagement.text031'), shortcut_update: tr('studioManagement.text032'), shortcut_folder_create: tr('studioManagement.text033'), shortcut_folder_rename: tr('studioManagement.text034'), shortcut_move: tr('studioManagement.text035') };
      rows.push({ id: "legacy_shortcut_management", name: "shortcut_manage (legacy)", desc: tr('studioManagement.text036', { value0: legacy.map(name => labels[name]).join("、") }), meta: tr('studioManagement.text037'), selected: true, locked: false, stale: false, disabled: false, builtin: false });
    }
    return rows;
  });
  const linkedToolRows = computed(() => allToolRows.value.filter(row => !!row.associatedSkill));
  const generalToolRows = computed(() => allToolRows.value.filter(row => !row.associatedSkill));
  const hasLegacySkillGrants = computed(() => linkedSkills.value.some(skill => boundSkillState(skill, form).mixed));

  /** The self-lock note: shown, never blocking — a read-and-discuss Agent is a
   *  legitimate definition, just probably not the one being drafted. */
  const toolWarning = computed(() => toolsetWarning(form, agentCapabilities.value ?? { skills: [] }));

  function toggleTool(name: string) {
    if (nativeToolSkill(name, agentCapabilities.value)) return;
    if (allToolRows.value.find((r) => r.id === name)?.locked) return;
    if (platformWorkflowToolNames.has(name) && !form.tools.includes(name)) return;
    if (name === "legacy_shortcut_management") {
      form.tools = form.tools.filter(tool => !legacyShortcutManagementNames.some(legacy => legacy === tool));
    } else if (name === "shortcut_manage") {
      const enabled = form.tools.includes(name);
      form.tools = form.tools.filter(tool => tool !== name && !legacyShortcutManagementNames.some(legacy => legacy === tool));
      if (!enabled) form.tools.push(name);
    } else form.tools = toggleId(form.tools, name);
    // Saved the way the server reads it: write brings edit.
    if (name === "write" && form.tools.includes("write") && !form.tools.includes("edit")) form.tools = [...form.tools, "edit"];
    capabilityEdited.tools = true;
    form.toolsInherited = false;
  }

  /** The base tools — everything no skill brings — in their four groups (agent/toolGroups.ts). */
  const toolGroups = computed(() => {
    const grouped = groupBaseTools(agentCapabilities.value?.builtin_tools ?? [], name => !!nativeToolSkill(name, agentCapabilities.value));
    return { groups: grouped.groups.map(group => ({ ...group, state: toolGroupState(group, form.tools) })), other: grouped.other };
  });

  /** One switch for a whole group: on unless everything in it is already on. */
  function toggleToolGroup(id: ToolGroupId) {
    const group = toolGroups.value.groups.find(candidate => candidate.id === id);
    if (!group || group.alwaysOn) return;
    // Like ticking shortcut_manage by name: the retired names it replaced go with either answer.
    const kept = group.tools.includes("shortcut_manage")
      ? form.tools.filter(tool => !legacyShortcutManagementNames.some(legacy => legacy === tool))
      : form.tools;
    form.tools = setToolGroup(group, kept, group.state !== "on");
    capabilityEdited.tools = true;
    form.toolsInherited = false;
  }

  const skillQuery = ref("");
  const mcpQuery = ref("");

  const skillOptions = computed(() => skillChoices(agentCapabilities.value?.skills ?? [], form.skills));
  const allSkillRows = computed<CapRow[]>(() => {
    const catalog = skillOptions.value.available;
    const rows: CapRow[] = catalog.map((s) => ({
      id: s.id,
      name: skillDisplayName(s),
      desc: skillSummary(s),
      meta: [s.name, s.package ? `${s.package_name} · v${s.package.version}` : '', skillStateLabel(s.state), s.hidden ? tr('studioManagement.text038') : "", s.builtin ? tr('studioManagement.text039') : "", s.native_tools?.length ? tr('studioManagement.text040', { value0: s.native_tools.length }) : s.tool_count ? tr('studioManagement.text041', { value0: s.tool_count }) : tr('studioManagement.text042')].filter(Boolean).join(" · "),
      selected: requiredBuiltinSkill(s) || form.skills.includes(s.id),
      locked: requiredBuiltinSkill(s) || (!form.skills.includes(s.id) && (s.state === 'revoked' || s.state === 'unavailable')),
      stale: false,
      disabled: s.state === 'revoked' || s.state === 'unavailable',
      builtin: !!s.builtin,
      nativeTools: linkedSkills.value.find(skill => skill.id === s.id)?.native_tools,
      mixed: linkedSkills.value.some(skill => skill.id === s.id) && boundSkillState(s, form).mixed,
    }));
    return rows;
  });

  const mcpStatusLabels: Record<string, string> = {
    get connected() { return tr('studioManagement.text043'); }, get connecting() { return tr('studioManagement.text044'); }, get disconnected() { return tr('studioManagement.text045'); }, get disabled() { return tr('studioManagement.text046'); },
  };
  const allMcpRows = computed<CapRow[]>(() => {
    const catalog = agentCapabilities.value?.mcp_servers ?? [];
    const rows: CapRow[] = catalog.map((m) => ({
      id: m.id,
      name: m.name || m.id,
      desc: m.name && m.name !== m.id ? m.id : "",
      // A disabled server's status moves out of the meta line into a badge so
      // the row's whole look, not one word, says "cannot be granted here".
      meta: [m.transport, m.enabled ? mcpStatusLabels[m.status] || m.status : "", tr('studioManagement.text047', { value0: m.tool_count })].filter(Boolean).join(" · "),
      selected: form.mcpServers.includes(m.id),
      // A disabled server keeps an existing selection but cannot gain one.
      locked: !m.enabled && !form.mcpServers.includes(m.id),
      stale: false,
      disabled: !m.enabled,
      builtin: false,
    }));
    const stale = unavailableSelected(
      form.mcpServers,
      catalog.map((m) => m.id),
    ).map((id) => ({
      id, name: id, desc: tr('studioManagement.text048'), meta: tr('studioManagement.text049'),
      selected: true, locked: false, stale: true, disabled: false, builtin: false,
    }));
    return [...rows, ...stale];
  });

  const filterRows = (rows: readonly CapRow[], q: string): CapRow[] => {
    const needle = q.trim().toLowerCase();
    if (!needle) return [...rows];
    return rows.filter((r) => `${r.name} ${r.desc} ${r.meta} ${r.id}`.toLowerCase().includes(needle));
  };
  const skillView = computed(() => filterRows(allSkillRows.value, skillQuery.value));
  const mcpView = computed(() => filterRows(allMcpRows.value, mcpQuery.value));

  // The parent hands the editing target to openEdit; we keep it for the
  // draft/ready footer logic rather than re-deriving it from a list.
  const editingAgent = ref<PlatformAgent | null>(null);

  function toggleModel(id: string) {
    const selection = toggleModelSelection(
      {
        models: form.models,
        defaultModel: form.model,
        skills: form.skills,
        mcpServers: form.mcpServers,
        tools: form.tools,
        skillsInherited: form.skillsInherited,
        mcpInherited: form.mcpInherited,
        toolsInherited: form.toolsInherited,
      },
      id,
    );
    form.models = selection.models;
    form.model = selection.defaultModel;
  }

  // A backup that is no longer one of the other ticked models (unticked, or
  // made the default) goes: the select offers only those, and so does the server.
  watch(() => [form.model, form.models.join("\u0000")], () => {
    if (form.fallbackModel && !fallbackFor(form)) form.fallbackModel = "";
  });

  function toggleSkill(id: string) {
    // System built-ins are not a grant to decide; the checkbox is disabled and
    // this guard keeps every other path honest too.
    if (builtinSkillIds.value.includes(id)) return;
    if (allSkillRows.value.find(r => r.id === id)?.locked) return;
    const linked = linkedSkills.value.find(skill => skill.id === id);
    if (linked) {
      const next = toggleSkillToolBinding(form, linked);
      form.skills = next.skills;
      form.tools = next.tools;
      form.skillToolBindings = next.skillToolBindings;
      capabilityEdited.tools = true;
      form.toolsInherited = false;
    } else form.skills = toggleId(form.skills, id);
    capabilityEdited.skills = true;
    form.skillsInherited = false;
  }

  // Built-ins ride every draft: they merge in as soon as the catalog names
  // them (create mode), and absorbing the merge into the baseline keeps an
  // untouched Agent from looking dirty merely because the system grew a skill.
  watch(builtinSkillIds, () => {
    const missing = builtinSkillIds.value.filter((id) => !form.skills.includes(id));
    if (!missing.length) return;
    const wasDirty = isDirty.value;
    form.skills = [...form.skills, ...missing];
    if (!wasDirty) baseline = snapshot();
  });

  // General tools retain the existing defaults; linked tools follow selected Skills.
  // A fresh draft whose catalog
  // arrived late (tools still empty — protected rows are locked, so an empty
  // list can only mean "not yet filled", never "user unchecked everything") or
  // an inherited legacy Agent checks everything the moment the catalog names
  // the tools, and the same baseline absorption keeps an untouched dialog clean.
  watch(
    () => agentCapabilities.value?.builtin_tools,
    (list) => {
      if (!list || capabilityEdited.tools || (mode.value === 'edit' && !form.toolsInherited) || (!form.toolsInherited && form.tools.length > 0)) return;
      const wasDirty = isDirty.value;
      form.tools = mode.value === 'create' ? defaultNativeTools(agentCapabilities.value, form.skills) : inheritedNativeTools(agentCapabilities.value);
      if (mode.value === 'create') form.skillToolBindings = linkedSkills.value.map(skill => skill.name);
      if (!wasDirty) baseline = snapshot();
    },
  );

  function toggleMcp(id: string) {
    form.mcpServers = toggleId(form.mcpServers, id);
    capabilityEdited.mcp = true;
    form.mcpInherited = false;
  }

  function removeUnavailableSkill(id: string) {
    const linked = linkedSkills.value.find(skill => skill.id === id);
    if (linked) {
      const next = setSkillToolBinding(form, linked, false);
      form.skills = next.skills; form.tools = next.tools; form.skillToolBindings = next.skillToolBindings;
      capabilityEdited.tools = true; form.toolsInherited = false;
    } else form.skills = form.skills.filter(selected => selected !== id);
    capabilityEdited.skills = true;
    form.skillsInherited = false;
  }

  function resetForm() {
    cancelGeneration('');
    generationCount.value = 3;
    form.name = "";
    form.description = "";
    form.instructions = "";
    // A new Agent: one default model selected, only system Skills, no MCP servers —
    // capability grants are deliberate, never inherited by accident. The native
    // tool set is the exception: it starts at the full default and narrows by
    // deliberate unchecking, because a draft without write/edit/bash is rarely
    // the intent.
    form.models = [defaultModelId(props.models)].filter(Boolean);
    form.model = form.models[0] ?? "";
    form.fallbackModel = "";
    form.skills = initialCreateSkills(agentCapabilities.value);
    form.mcpServers = [];
    // toolsInherited stays false for a fresh draft: the full set is a default
    // here, not an inheritance being reported. When the catalog has not arrived
    // yet the list is empty and the builtin_tools watch fills it on arrival.
    form.tools = defaultNativeTools(agentCapabilities.value, form.skills);
    form.skillToolBindings = linkedSkills.value.map(skill => skill.name);
    runtimeSkillValidation.value = { pending: false, error: '', plan: null };
    form.skillsInherited = false;
    form.mcpInherited = false;
    form.toolsInherited = false;
    skillQuery.value = "";
    mcpQuery.value = "";
    form.color = AVATAR_COLORS[0];
    form.icon = "spark";
    form.category = "general";
    form.starters = emptyStarters();
    attemptedSubmit.value = false;
    editingId.value = null;
    editingAgent.value = null;
    Object.assign(capabilityEdited, { skills: false, mcp: false, tools: false });
    templateId.value = null;
    confirmDiscard.value = false;
    capsApplied.value = false;
  }

  /** Templates refill identity and starters only. Capability choices — models,
   *  default, Skills, MCP — survive every template switch (withTemplate). */
  function applyTemplate(tpl: AgentTemplate | null) {
    Object.assign(form, withTemplate({ ...form }, tpl));
    initialRole.value = form.instructions;
    if (!form.models.length) {
      form.models = [defaultModelId(props.models)].filter(Boolean);
      form.model = form.models[0] ?? "";
    }
    templateId.value = tpl ? tpl.id : null;
  }

  async function present() {
    initialRole.value = form.instructions;
    baseline = snapshot();
    closing.value = false;
    dlg.value?.showModal();
    await nextTick();
    nameInput.value?.focus();
  }

  function openCreate(_agents: readonly PlatformAgent[] = [], presetSkills: string[] = [], name = '') {
    resetForm();
    form.skills = initialCreateSkills(agentCapabilities.value, presetSkills);
    form.tools = defaultNativeTools(agentCapabilities.value, form.skills);
    if (name) form.name = name;
    mode.value = "create";
    void present();
  }

  /** Skills to switch on once the catalog is in: "add to this Agent" from the skills page. */
  let pendingSkills: string[] = [];

  function openEdit(agent: PlatformAgent, _agents: readonly PlatformAgent[] = [], addSkills: string[] = []) {
    resetForm();
    pendingSkills = [...addSkills];
    // The draft and optimistic lock belong to the definition the user opened.
    // A later list refresh must not silently rebase an in-progress edit.
    editingAgent.value = JSON.parse(JSON.stringify(agent)) as PlatformAgent;
    form.name = agent.name;
    form.description = agent.description;
    form.instructions = roleForEditor(agent);
    form.model = agent.model;
    // Model truth is already available from the Agent itself. Seed it now so an
    // async capability fetch (or a failed one) never renders the saved default
    // as unchecked. Skill/MCP inheritance still waits for the real catalog.
    const savedModels = [...new Set(agent.models ?? (agent.model ? [agent.model] : []))];
    form.models = savedModels;
    form.model = savedModels.includes(agent.model) ? agent.model : savedModels[0] ?? "";
    // Only a backup that still fits opens as chosen (the server keeps no other).
    form.fallbackModel = agent.fallback_model ?? "";
    form.fallbackModel = fallbackFor(form);
    form.skills = agent.skills ? [...new Set(agent.skills)] : [];
    form.mcpServers = agent.mcp_servers ? [...new Set(agent.mcp_servers)] : [];
    form.tools = agent.tools ? [...new Set(agent.tools)] : [];
    form.skillToolBindings = agent.skill_tool_bindings === undefined ? undefined : [...new Set(agent.skill_tool_bindings)];
    form.skillsInherited = agent.skills === undefined;
    form.mcpInherited = agent.mcp_servers === undefined;
    form.toolsInherited = agent.tools === undefined;
    form.color = agent.color || AVATAR_COLORS[0];
    form.icon = agent.icon || "spark";
    form.category = agent.category || "general";
    form.starters = padStarters(agent.starters.map(normalizeStarter));
    mode.value = "edit";
    editingId.value = agent.id;
    applyAgentCapabilities();
    void present();
  }

  /** Fill the capability selection from the saved Agent once the catalog is
   *  in. Legacy Agents (omitted arrays) open with the full inherited catalog
   *  checked; explicit arrays — even stale ones — are honored as saved. */
  function applyAgentCapabilities() {
    const agent = editingAgent.value;
    if (!agent || !agentCapabilities.value || capsApplied.value) return;
    // Applying the saved selection is not a user edit. If the catalog arrived
    // after present(), absorbing it into the baseline keeps an untouched legacy
    // Agent from looking dirty merely because inheritance was made visible.
    const wasDirty = isDirty.value;
  	const sel = initialCapabilities(agent, agentCapabilities.value);
  	// Models were seeded from the definition synchronously and do not depend on
  	// this catalog. Only untouched capability groups may initialize late.
  	if (!capabilityEdited.skills) { form.skills = sel.skills; form.skillsInherited = sel.skillsInherited; }
  	if (!capabilityEdited.mcp) { form.mcpServers = sel.mcpServers; form.mcpInherited = sel.mcpInherited; }
  	if (!capabilityEdited.tools) { form.tools = sel.tools; form.toolsInherited = sel.toolsInherited; form.skillToolBindings = sel.skillToolBindings; }
  	// The saved definition predates the always-on built-ins at worst; the
  	// union here keeps an explicit "no skills" Agent meaning "no extra
  	// skills" rather than "no system skills".
  	const missingBuiltins = builtinSkillIds.value.filter((id) => !form.skills.includes(id));
  	if (missingBuiltins.length) form.skills = [...form.skills, ...missingBuiltins];
    form.tools = linkedNativeTools(form, agentCapabilities.value);
    capsApplied.value = true;
    if (!wasDirty) baseline = snapshot();
    // After the baseline: an added skill is a change to look over and save.
    for (const id of pendingSkills.splice(0)) {
      if (!allSkillRows.value.find(row => row.id === id)?.selected) toggleSkill(id);
    }
  }

  watch(
    () => agentCapabilities.value,
    () => {
      if (mode.value === "edit" && !capsApplied.value) applyAgentCapabilities();
    },
  );

  /** Close without a dirty check — the parent's creationSucceeded() after a
      successful save, or the confirmed discard. */
  function close() {
    if (closing.value) return;
    cancelGeneration('');
    closing.value = true;
    // Let the exit transition play before the dialog actually closes.
    setTimeout(() => dlg.value?.close(), 140);
  }

  function onClosed() {
    // The native close event: state resets here so reopening is always clean.
    closing.value = false;
    confirmDiscard.value = false;
    emit("closed");
  }

  function requestClose() {
    if (props.saving || closing.value) return;
    if (isDirty.value) {
      confirmDiscard.value = true;
      return;
    }
    close();
  }

  /** Esc on a modal dialog fires cancel, which closes by default — prevent that
      so the dirty check runs first. */
  function onCancel(e: Event) {
    e.preventDefault();
    if (confirmDiscard.value) {
      confirmDiscard.value = false;
      return;
    }
    requestClose();
  }

  function submitCreate(enterChat: boolean) {
    attemptedSubmit.value = true;
    if (!canSubmit.value || props.saving) return;
    if (enterChat && !canPublish.value) return;
    emit("create", formInput(enterChat ? "ready" : "draft"), enterChat);
  }

  function submitEdit(status?: "ready" | "draft") {
    attemptedSubmit.value = true;
    if (!canSubmit.value || props.saving || !editingId.value) return;
    const original = editingAgent.value;
    const targetStatus = status ?? original?.status ?? 'ready';
    if (targetStatus === 'ready' && !canPublish.value) return;
    if (original) emit("update", editingId.value, formInput(targetStatus), original.revision);
  }


  const editingIsDraft = computed(() => editingAgent.value?.status === "draft");

  return {
    mode,
    editingId,
    attemptedSubmit,
    confirmDiscard,
    closing,
    templateId,
    saveTemplate,
    removeTemplate,
    addStarter,
    removeStarter,
    capsApplied,
    capabilityEdited,
    form,
    initialRole,
    roleLength,
    draft,
    snapshot,
    isDirty,
    errors,
    isValid,
    showErr,
    platformWorkflowToolNames,
    agentCapabilities,
    capabilitiesReady,
    skillSelection,
    runtimeSkillMode,
    runtimeSkillValidation,
    canSubmit,
    canPublish,
    generationCount,
    generating,
    generationError,
    generationMessage,
    generationMax,
    generationReason,
    canGenerate,
    generationContext,
    cancelGeneration,
    generateStarters,
    formInput,
    modelRows,
    builtinSkillIds,
    linkedSkills,
    allToolRows,
    linkedToolRows,
    generalToolRows,
    hasLegacySkillGrants,
    toolWarning,
    toggleTool,
    toolGroups,
    toggleToolGroup,
    skillQuery,
    mcpQuery,
    skillOptions,
    allSkillRows,
    mcpStatusLabels,
    allMcpRows,
    filterRows,
    skillView,
    mcpView,
    editingAgent,
    toggleModel,
    toggleSkill,
    toggleMcp,
    removeUnavailableSkill,
    resetForm,
    applyTemplate,
    present,
    openCreate,
    openEdit,
    applyAgentCapabilities,
    close,
    onClosed,
    requestClose,
    onCancel,
    submitCreate,
    submitEdit,
    editingIsDraft,
  };
}
