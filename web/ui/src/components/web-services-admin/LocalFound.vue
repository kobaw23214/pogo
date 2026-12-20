<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import type { LocalSummary } from "@/api/webDependencies";
import { IconChevronDown, IconChevronRight } from "../settings/icons";
import { sayBytes } from "./amounts";

/** What an import made of a local repository (ui-details 63): what it was
 *  found to be, in which folder of the archive, how many of its files are
 *  taken; the lists of versions made of them; what is left out, by why, with an
 *  example where the files say more than the reason. The left out are open to
 *  begin with when they are few. `folded`: at phone width all of it is one line
 *  that opens. */
const props = defineProps<{ local: LocalSummary; folded?: boolean }>();
const { t, locale } = useI18n();
const say = (key: string, params: Record<string, unknown> = {}, n = 1) => t(`webServiceSettings.cache.reviewing.local.${key}`, params, n);
const size = (bytes: number) => sayBytes(t, String(locale.value), bytes);
const count = (n: number) => new Intl.NumberFormat(String(locale.value)).format(n);
const uid = useId();

/** Of these, which file it was says more than why. */
const NAMED = new Set(["outside", "duplicate", "unknown"]);
const skipped = computed(() => props.local.skipped ?? []);
const total = computed(() => skipped.value.reduce((sum, skip) => sum + skip.count, 0));
const skipsOpen = ref<boolean | null>(null);
const skipsShown = computed(() => skipsOpen.value ?? skipped.value.length <= 5);
const open = ref(false);
</script>

<template>
  <section class="found" :class="{ 'is-folded': folded && !open }" data-testid="ws-admin-cache-review-local">
    <button v-if="folded" type="button" class="found__fold" :aria-expanded="open" :aria-controls="`${uid}-all`" @click="open = !open">
      <component :is="open ? IconChevronDown : IconChevronRight" class="found__chevron" />{{ total ? say("foldedSkipped", { n: count(total) }, total) : say("title") }}
    </button>
    <div v-if="!folded || open" :id="`${uid}-all`" class="found__all">
      <h4 v-if="!folded" class="found__title">{{ say("title") }}</h4>
      <ul class="forms">
        <li v-for="form in local.forms" :key="form.form" class="form" :data-form="form.form">
          <span class="form__name">{{ say(`form.${form.form}`) }}</span>
          <span class="form__root"><template v-if="form.root">{{ say("rootIn") }}<code>{{ form.root }}</code></template></span>
          <span class="form__count">{{ say("files", { n: count(form.files), size: size(form.bytes) }, form.files) }}</span>
        </li>
      </ul>
      <p v-if="local.made" class="found__note">{{ say("made", { n: count(local.made) }, local.made) }}</p>
      <template v-if="total">
        <button type="button" class="found__skips" :aria-expanded="skipsShown" :aria-controls="`${uid}-skips`" @click="skipsOpen = !skipsShown">
          <component :is="skipsShown ? IconChevronDown : IconChevronRight" class="found__chevron" />{{ say("skipped", { n: count(total) }, total) }}
        </button>
        <ul v-if="skipsShown" :id="`${uid}-skips`" class="skips" data-testid="ws-admin-cache-review-skipped">
          <li v-for="skip in skipped" :key="skip.why" :data-why="skip.why">
            <span class="skips__why">{{ say(`why.${skip.why}`) }}<span v-if="NAMED.has(skip.why) && skip.examples?.length" class="skips__example">{{ say("example") }}<code>{{ skip.examples[0] }}</code></span></span>
            <span class="skips__count">{{ say("count", { n: count(skip.count) }, skip.count) }}</span>
          </li>
        </ul>
      </template>
    </div>
  </section>
</template>

<style scoped>
.found {
  margin: 0 0 14px;
  padding: 10px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.found.is-folded {
  padding: 0;
  background: transparent;
}

.found__title {
  margin: 0 0 4px;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  font-weight: 600;
  line-height: var(--pg-line-aux);
}

.forms,
.skips {
  margin: 0;
  padding: 0;
  list-style: none;
}

.form {
  display: grid;
  grid-template-columns: 132px minmax(0, 1fr) auto;
  align-items: baseline;
  gap: 2px 12px;
  padding: 6px 0;
  border-top: 1px solid var(--el-border-color-light);
}

.form:first-child {
  border-top: 0;
}

.form__name {
  color: var(--el-text-color-primary);
  font-weight: 600;
}

.form__root {
  min-width: 0;
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}

.form__root code,
.skips__example code {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
}

.form__count {
  color: var(--el-text-color-primary);
  font-variant-numeric: tabular-nums;
  text-align: end;
  white-space: nowrap;
}

.found__note {
  margin: 4px 0 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.found__skips,
.found__fold {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-top: 8px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-weight: 600;
  cursor: pointer;
}

.found__fold {
  margin-top: 0;
}

.found__chevron {
  flex: none;
  width: 14px;
  height: 14px;
  color: var(--el-text-color-secondary);
}

.skips {
  margin-top: 2px;
  padding-left: 18px;
}

.skips li {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  padding: 2px 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.skips__why {
  min-width: 0;
  overflow-wrap: anywhere;
}

.skips__example {
  margin-left: 12px;
  color: var(--el-text-color-secondary);
}

.skips__count {
  flex: none;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 600px) {
  .form {
    grid-template-columns: minmax(0, 1fr) auto;
  }

  .form__root {
    grid-column: 1 / -1;
    grid-row: 2;
  }
}
</style>
