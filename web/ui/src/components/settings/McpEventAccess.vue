<script setup lang="ts">
import { onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import { mcpEvents, mcpEventErrorMessage, type EventSettings } from "@/api/mcpEvents";
import { PgButton } from "@/components/base";

const props = defineProps<{ sources: string[]; revision: number }>();
const { t, locale } = useI18n();
const stamp = (at: number) => new Date(at).toLocaleString(locale.value);
const evidenceFor = ref(""),
  retention = ref("");
const settings = ref<EventSettings>();
const accounts = ref<string[]>([]),
  source = ref(""),
  username = ref("");
const busy = ref(false),
  error = ref("");
async function act(work: () => Promise<unknown>, reload = true) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await work();
    if (reload) await reloadSettings();
  } catch (e) {
    error.value = mcpEventErrorMessage(e, t);
  } finally {
    busy.value = false;
  }
}
let loadNumber = 0;
async function reloadSettings() {
  const ticket = ++loadNumber;
  try {
    const current = await mcpEvents.settings();
    if (ticket === loadNumber) settings.value = current;
  } catch (issue) {
    if (ticket === loadNumber) error.value = mcpEventErrorMessage(issue, t);
  }
}
watch(() => props.revision, reloadSettings);
function toggle(value: unknown) {
  void act(() => mcpEvents.switch(Boolean(value)));
}
// A grant made here always uses the source as it is configured (the operator
// identity). Per-account credentials exist only when someone writes mcp_tokens
// into users.json by hand, so offering them here mostly led to a refused grant.
function grantSource() {
  void act(() => mcpEvents.grant(username.value, source.value, "operator"));
}
onMounted(
  () =>
    void act(async () => {
      await reloadSettings();
      if (!settings.value) return;
      if (settings.value.multi_account)
        accounts.value = (await api.accounts()).accounts.map((a) => a.username);
    }, false),
);
</script>
<template>
  <section class="cfg-panel event-access">
    <div class="cfg-panel__head">
      <h2 class="cfg-panel__title">{{ t("mcpEvents.title") }}</h2>
      <span class="cfg-space" />
      <el-switch
        v-if="settings"
        :model-value="settings.enabled"
        :aria-label="t('mcpEvents.title')"
        :disabled="busy"
        @change="toggle"
      />
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="settings">
      <p>{{ t(settings.enabled ? "mcpEvents.accessHint" : "mcpEvents.offHint") }}</p>
      <form v-if="settings.enabled" @submit.prevent="grantSource">
        <label v-if="settings.multi_account"
          >{{ t("mcpEvents.account")
          }}<select v-model="username" required>
            <option value="" disabled>—</option>
            <option v-for="name in accounts" :key="name">{{ name }}</option>
          </select></label
        >
        <label
          >{{ t("mcpEvents.source")
          }}<select v-model="source" required>
            <option value="" disabled>—</option>
            <option v-for="name in props.sources" :key="name">{{ name }}</option>
          </select></label
        >
        <button type="submit" :disabled="busy || !source || (settings.multi_account && !username)">
          {{ t("mcpEvents.grant") }}
        </button>
      </form>
      <div v-for="g in settings.grants" :key="g.id" class="grant">
        <span
          >{{ g.username || t("mcpEvents.local") }} · {{ g.source_name
          }}{{ g.identity_mode === "account" ? " · " + t("mcpEvents.personal") : "" }}</span
        >
        <small v-if="g.source_disabled">{{ t("mcpEvents.states.source_disabled") }}</small>
        <small v-if="g.replay"
          >{{ t("mcpEvents.verified") }} · {{ stamp(g.replay.at) }} · {{ g.replay.retention }}</small
        >
        <PgButton
          size="sm"
          @click="
            evidenceFor = g.id;
            retention = g.replay?.retention || '';
          "
          >{{ t("mcpEvents.recordReplay") }}</PgButton
        >
        <PgButton size="sm" :disabled="busy" @click="act(() => mcpEvents.revoke(g.id))">{{
          t("mcpEvents.revoke")
        }}</PgButton>
        <form
          v-if="evidenceFor === g.id"
          @submit.prevent="
            act(async () => {
              await mcpEvents.recordReplay(g.id, retention);
              evidenceFor = '';
            })
          "
        >
          <label
            >{{ t("mcpEvents.retention") }}<input v-model.trim="retention" maxlength="512" required
          /></label>
          <button type="submit" :disabled="busy">{{ t("mcpEvents.recordReplay") }}</button>
          <button type="button" @click="evidenceFor = ''">{{ t("mcpEvents.back") }}</button>
        </form>
      </div>
      <details v-if="settings.history?.length">
        <summary>{{ t("mcpEvents.audit") }}</summary>
        <div v-for="(change, i) in settings.history" :key="i" class="grant">
          <time>{{ stamp(change.at) }}</time
          ><span>{{ t("mcpEvents.states." + change.kind) }}</span
          ><span>{{ change.actor }} {{ change.account }} {{ change.source }}</span>
        </div>
      </details>
    </template>
  </section>
</template>
<style scoped>
/* Twenty in, like the panel's own heading (.cfg-panel__head): at sixteen the
   words under "MCP 事件触发" started 4px to the left of it. */
.event-access p,
.event-access form,
.grant {
  margin: 0;
  padding: 10px 20px;
}
.event-access p {
  color: var(--el-text-color-secondary);
}
.event-access [role="alert"] {
  color: var(--pg-danger-text);
}
.event-access form,
.grant {
  display: flex;
  gap: 10px;
  align-items: end;
  flex-wrap: wrap;
}
.grant {
  align-items: center;
  justify-content: space-between;
  border-top: 1px solid var(--el-border-color-lighter);
}
.event-access label {
  display: grid;
  gap: 4px;
  font-size: 0.8125rem;
}
.event-access select,
.event-access button[type="submit"] {
  padding: 6px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-tag);
  background: var(--el-bg-color);
  color: inherit;
}
</style>
