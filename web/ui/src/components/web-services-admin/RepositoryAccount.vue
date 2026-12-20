<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import type { DependencyRepository } from "@/api/webDependencies";
import { PgField } from "@/components/base";
import { IconCheck } from "../settings/icons";
import "../settings/configPanels.scss";
import { moveFocus } from "./moveFocus";
import { accountIsElsewhere, type AccountDraft, type AccountType, type RepositoryDraft } from "./repositoryDraft";

/**
 * The account of a repository (ui-details 38: a saved secret is never shown).
 * It only goes in. One that is saved stays until it is replaced or removed —
 * except that it is not sent anywhere else than where it was entered for, so
 * that with another address there is only entering it again, or removing it.
 */
const props = defineProps<{ saved: DependencyRepository; draft: RepositoryDraft; disabled: boolean; error?: string }>();
const emit = defineEmits<{ change: [account: AccountDraft | null] }>();
const { t } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}) => t(`webServiceSettings.repos.form.${key}`, params);

const elsewhere = computed(() => accountIsElsewhere(props.saved, props.draft));
const type = computed<AccountType>(() => props.draft.account?.type ?? "none");
/** Nothing is being entered: the saved account, or that it goes. */
const resting = computed(() => props.saved.account.saved && (!props.draft.account || type.value === "none"));
/** With the address it was entered for, the saved account can still be kept. */
const canKeep = computed(() => props.saved.account.saved && !accountIsElsewhere(props.saved, { ...props.draft, account: null }));

const blank = (kind: AccountType): AccountDraft => ({ type: kind, username: "", secret: "" });
const root = ref<HTMLElement | null>(null);
/** What was pressed goes away with what it did: focus goes to what came instead. */
function next(account: AccountDraft | null) {
  emit("change", account);
  moveFocus(() => root.value, "[data-first]", "button, input");
}
const enterAgain = () => next(blank(props.saved.account.type ?? "basic"));
const remove = () => next(blank("none"));
const keep = () => next(null);
function choose(kind: AccountType) {
  // Without a saved account, none is simply as it was.
  if (kind === "none") next(props.saved.account.saved ? blank("none") : null);
  else emit("change", { ...(props.draft.account ?? blank(kind)), type: kind });
}
function set(part: Partial<AccountDraft>) {
  emit("change", { ...(props.draft.account ?? blank("basic")), ...part });
}
</script>

<template>
  <PgField :label="say('account')" :hint="say('accountHint')" :error="error" group data-testid="ws-admin-repo-account">
    <template #default="{ describedby, invalid }">
      <div ref="root" class="account">
        <div v-if="resting" class="account__saved" :class="{ 'is-loose': elsewhere }">
          <template v-if="elsewhere">
            <span class="account__text">{{ say("elsewhere") }}</span>
            <button type="button" class="cfg-link" :disabled="disabled" data-testid="ws-admin-repo-account-again" @click="enterAgain">{{ say("enter") }}</button>
            <button type="button" class="cfg-link" :disabled="disabled" data-testid="ws-admin-repo-account-remove" @click="remove">{{ say("remove") }}</button>
          </template>
          <template v-else-if="draft.account">
            <span class="account__text">{{ say("removed") }}</span>
            <button v-if="canKeep" type="button" class="cfg-link" :disabled="disabled" @click="keep">{{ say("restore") }}</button>
            <button v-else type="button" class="cfg-link" :disabled="disabled" @click="enterAgain">{{ say("enter") }}</button>
          </template>
          <template v-else>
            <IconCheck class="account__tick" />
            <span class="account__text">{{ say(saved.account.type === "bearer" ? "savedBearer" : "savedBasic") }}</span>
            <button type="button" class="cfg-link" :disabled="disabled" data-testid="ws-admin-repo-account-replace" @click="enterAgain">{{ say("replace") }}</button>
            <button type="button" class="cfg-link" :disabled="disabled" data-testid="ws-admin-repo-account-remove" @click="remove">{{ say("remove") }}</button>
          </template>
        </div>
        <template v-else>
          <div class="account__row">
            <el-select :model-value="type" :aria-label="say('accountType')" :aria-describedby="describedby" :disabled="disabled" data-testid="ws-admin-repo-account-type" @update:model-value="choose($event as AccountType)">
              <el-option v-for="option in (['none', 'basic', 'bearer'] as const)" :key="option" :value="option" :label="say(option)" />
            </el-select>
            <button v-if="draft.account && canKeep" type="button" class="cfg-link" :disabled="disabled" @click="keep">{{ say("keep") }}</button>
          </div>
          <div v-if="type !== 'none'" class="account__row">
            <el-input v-if="type === 'basic'" :model-value="draft.account?.username ?? ''" :class="{ 'is-invalid': invalid }" :aria-label="say('username')" :placeholder="say('username')" :aria-invalid="invalid || undefined" :disabled="disabled" autocomplete="off" autocapitalize="off" spellcheck="false" data-first data-testid="ws-admin-repo-username" @update:model-value="set({ username: $event })" />
            <el-input :key="type" :model-value="draft.account?.secret ?? ''" :class="{ 'is-invalid': invalid }" type="password" :aria-label="say(type === 'basic' ? 'password' : 'key')" :placeholder="say(type === 'basic' ? 'password' : 'key')" :aria-invalid="invalid || undefined" :disabled="disabled" autocomplete="new-password" :data-first="type === 'bearer' ? '' : undefined" data-testid="ws-admin-repo-secret" @update:model-value="set({ secret: $event })" />
          </div>
        </template>
      </div>
    </template>
  </PgField>
</template>

<style scoped>
.account {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.account__row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.account__row > :deep(:is(.el-select, .el-input)) {
  flex: 1 1 0;
  min-width: 0;
}

/* A saved value: a filled row the height of an input (SecretField.vue). */
.account__saved {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0 4px;
  min-height: 36px;
  padding: 0 6px 0 10px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
}

.account__saved.is-loose {
  border-color: var(--el-border-color);
  background: transparent;
}

.account__tick {
  flex: none;
  margin-right: 4px;
  color: var(--pg-success-text);
}

.account__text {
  flex: 1 1 auto;
  min-width: 0;
  padding: 4px 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}
</style>
