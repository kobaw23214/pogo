<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { ElMessage } from "element-plus";
import { api } from "@/api/client";
import { avatarImage, avatarSrc, noteAvatar } from "@/agent/avatars";
import MemberAvatar from "@/components/MemberAvatar.vue";

/**
 * The signed-in account's own avatar: pick a picture (its centre square is
 * kept and scaled down before upload) or remove it, which brings back the
 * first character of the name. Everyone in the account's rooms sees it.
 */
const props = defineProps<{ modelValue: boolean; name: string }>();
const emit = defineEmits<{ "update:modelValue": [boolean] }>();
const { t } = useI18n();
const picker = ref<HTMLInputElement | null>(null);
const busy = ref(false);
const hasAvatar = computed(() => !!avatarSrc(props.name));

function failed(err: unknown) {
  ElMessage.error(t("avatar.failed", { error: err instanceof Error ? err.message : String(err) }));
}

async function picked(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file || busy.value) return;
  busy.value = true;
  try {
    let image: Blob;
    try {
      image = await avatarImage(file);
    } catch {
      ElMessage.error(t("avatar.notImage"));
      return;
    }
    const out = await api.uploadAvatar(image);
    noteAvatar(props.name, out.version);
    ElMessage.success(t("avatar.uploaded"));
  } catch (err) {
    failed(err);
  } finally {
    busy.value = false;
  }
}

async function remove() {
  if (busy.value) return;
  busy.value = true;
  try {
    await api.removeAvatar();
    noteAvatar(props.name, null);
    ElMessage.success(t("avatar.removed"));
  } catch (err) {
    failed(err);
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <el-dialog
    :model-value="modelValue"
    :title="t('avatar.title')"
    width="min(380px, 92vw)"
    append-to-body
    @update:model-value="(v: boolean) => emit('update:modelValue', v)"
  >
    <div class="avatar-set" data-testid="avatar-dialog">
      <span class="avatar-big" aria-hidden="true"><MemberAvatar :name="name" /></span>
      <strong class="avatar-name">{{ name }}</strong>
      <p class="avatar-hint">{{ t('avatar.hint') }}</p>
      <input ref="picker" type="file" accept="image/png,image/jpeg,image/gif,image/webp" hidden data-testid="avatar-file" @change="picked" />
    </div>
    <template #footer>
      <button v-if="hasAvatar" type="button" class="av-btn ghost" :disabled="busy" data-testid="avatar-remove" @click="remove">{{ t('avatar.remove') }}</button>
      <button type="button" class="av-btn solid" :disabled="busy" data-testid="avatar-upload" @click="picker?.click()">
        {{ busy ? t('avatar.uploading') : t('avatar.upload') }}
      </button>
    </template>
  </el-dialog>
</template>

<style scoped>
.avatar-set {
  display: grid;
  justify-items: center;
  gap: 10px;
  padding: 6px 0 2px;
}
.avatar-big {
  width: 88px;
  height: 88px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
  background: var(--pg-accent-wash, var(--el-fill-color));
  color: var(--pg-accent-text);
  font-size: 2.125rem;
  font-weight: 600;
  box-shadow: inset 0 0 0 1px var(--pg-accent-line, var(--el-border-color-lighter));
}
.avatar-name {
  font-size: 0.875rem;
  color: var(--el-text-color-primary);
}
.avatar-hint {
  margin: 0;
  max-width: 300px;
  text-align: center;
  font-size: 0.75rem;
  line-height: 1.6;
  color: var(--el-text-color-secondary);
}
.av-btn {
  border-radius: var(--pg-radius-control);
  padding: 8px 16px;
  font: inherit;
  font-size: 0.8125rem;
  cursor: pointer;
  border: 1px solid var(--el-border-color);
  background: transparent;
  color: var(--el-text-color-primary);
}
.av-btn + .av-btn {
  margin-left: 8px;
}
.av-btn.solid {
  border-color: var(--pg-solid);
  background: var(--pg-solid);
  color: var(--pg-on-solid);
}
.av-btn:disabled {
  opacity: 0.55;
  cursor: wait;
}
</style>
