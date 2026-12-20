<script setup lang="ts">
import { computed, h, ref } from "vue";
import { ElMessageBox } from "element-plus";
import { PgBreathingDot, PgButton, PgEmpty, PgIconButton, PgMenu, PgSegmented, PgTabs, toast, vTip, type PgMenuEntry } from "../src/components/base";
import { THEMES, applyTheme, currentThemeId } from "../src/theme";
// The empty places show the family's own icons: what a panel would pass.
import { Lightning, Skill, Warning } from "../src/components/icons/lineIcons";

// Sample copy only. The page exists to look at the base components together,
// in every skin, and to drive them from a keyboard.
const icon = (...paths: string[]) => ({
  render: () =>
    h("svg", { viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", "stroke-width": 1.75, "stroke-linecap": "round", "stroke-linejoin": "round", width: 16, height: 16 },
      paths.map((d) => h("path", { d }))),
});
const Plus = icon("M12 5v14M5 12h14");
const Copy = icon("M9 9h11v11H9z", "M5 15V6a2 2 0 0 1 2-2h9");
const Pencil = icon("M4 20h4L19 9l-4-4L4 16z");
const Retry = icon("M4 12a8 8 0 1 0 2.5-5.8", "M4 4v5h5");
const Trash = icon("M5 7h14M10 7V5h4v2M7 7l1 12h8l1-12");
const Pin = icon("M12 19V7M7 11l5-5 5 5M6 4h12");
const Export = icon("M12 4v11M7 11l5 5 5-5M5 20h14");
const More = { render: () => h("svg", { viewBox: "0 0 24 24", fill: "currentColor", width: 16, height: 16 }, [6, 12, 18].map((cx) => h("circle", { cx, cy: 12, r: 1.5 }))) };
const Grid = icon("M4 4h7v7H4z", "M13 4h7v7h-7z", "M4 13h7v7H4z", "M13 13h7v7h-7z");
const List = icon("M5 7h14M5 12h14M5 17h14");
const Lock = icon("M5 11h14v9H5z", "M8 11V8a4 4 0 0 1 8 0v3");
const Shield = icon("M12 3l7 3v6c0 4.5-3 7.6-7 9-4-1.4-7-4.5-7-9V6z");
const Warn = { render: () => h("svg", { viewBox: "0 0 24 24", fill: "none", stroke: "var(--pg-warning-text)", "stroke-width": 2, "stroke-linecap": "round", "stroke-linejoin": "round", width: 16, height: 16 }, [h("path", { d: "M12 4l9 16H3z" }), h("path", { d: "M12 10v4.5" }), h("path", { d: "M12 17.4v.2" })]) };

const saving = ref(false);
function save() {
  saving.value = true;
  setTimeout(() => {
    saving.value = false;
    toast("已保存", { tone: "success" });
  }, 1600);
}

const ask = ref("commands");
const askItems = computed<PgMenuEntry[]>(() => [
  { heading: "什么时候问我" },
  { key: "always", label: "每步都问", description: "改文件、运行命令前都先问你", icon: Lock, checked: ask.value === "always" },
  { key: "commands", label: "只问命令", description: "默认。只在运行命令前问你", icon: Shield, checked: ask.value === "commands" },
  { separator: true },
  { key: "never", label: "不用问", description: "直接改文件、运行命令，不再询问", icon: Warn, checked: ask.value === "never" },
]);
const askLabel = computed(() => ({ always: "每步都问", commands: "只问命令", never: "不用问" })[ask.value]);

const model = ref("demo-model");
const modelItems = computed<PgMenuEntry[]>(() => [
  { key: "demo-model", label: "demo-model", hint: "上下文 200K", checked: model.value === "demo-model" },
  { key: "demo-fast", label: "demo-fast", hint: "更快，上下文较小", checked: model.value === "demo-fast" },
  { key: "demo-vision", label: "demo-vision", hint: "可以看图", checked: model.value === "demo-vision" },
  { separator: true },
  { key: "manage", label: "管理模型" },
]);

const sessionItems: PgMenuEntry[] = [
  { key: "pin", label: "置顶", icon: Pin },
  { key: "rename", label: "重命名", icon: Pencil },
  { key: "export", label: "导出为 Markdown", icon: Export },
  { key: "share", label: "分享（还没开放）", disabled: true },
  { separator: true },
  { key: "delete", label: "删除", icon: Trash, danger: true },
];
const lastChoice = ref("还没选");

const status = ref<"all" | "ready" | "draft">("all");
const view = ref<"grid" | "list">("grid");
const tab = ref<"providers" | "models" | "file">("providers");

// Element Plus, to check it is drawn the same way. (Not named elSwitch and
// so on: a setup binding with that name would be taken for <el-switch>.)
const sampleSwitch = ref(true);
const sampleCheck = ref(true);
const sampleRadio = ref("commands");
const sampleSegment = ref("preview");
const sampleModel = ref("demo-model");
const sampleName = ref("");
const dialog = ref(false);
function confirmDelete() {
  void ElMessageBox.confirm("“评估这个工作区”和其中的 3 轮对话会被删除，无法恢复。工作区里的文件不受影响。", "删除这个会话？", {
    confirmButtonText: "删除", cancelButtonText: "取消", confirmButtonClass: "el-button--danger", autofocus: false,
  }).then(() => toast("会话已删除", { action: { label: "撤销", run: () => toast("已恢复") } }), () => {});
}

const sizes = [
  ["title", "标题", "20 / 28 · 600"], ["body", "正文", "16 / 28"], ["ui", "界面", "14 / 22"],
  ["aux", "辅助", "13 / 20"], ["note", "注记", "12 / 18"], ["code", "代码", "13 / 20 · 等宽"],
] as const;
const radii = [["tag", "6 · 标签、角标"], ["control", "8 · 按钮、输入"], ["card", "12 · 卡片、弹层"], ["bubble", "16 · 输入框、气泡"], ["full", "全圆"]] as const;
const inks = [
  ["--el-text-color-primary", "主文字"], ["--el-text-color-regular", "常规文字"], ["--el-text-color-secondary", "次要文字"],
  ["--el-text-color-placeholder", "占位文字"], ["--pg-accent-text", "强调色文字"], ["--pg-danger-text", "危险文字"],
  ["--pg-warning-text", "注意文字"], ["--pg-success-text", "完成文字"],
] as const;
</script>

<template>
  <main class="gallery">
    <header class="gallery-head">
      <div>
        <h1>基础组件</h1>
        <p>src/components/base 里的每一个，和它们对着画的那组变量。换皮肤、只用键盘走一遍，都在这一页。</p>
      </div>
      <label class="skin">皮肤
        <select :value="currentThemeId" data-testid="skin" @change="applyTheme(($event.target as HTMLSelectElement).value, false)">
          <option v-for="theme in THEMES" :key="theme.id" :value="theme.id">{{ theme.name }}</option>
        </select>
      </label>
    </header>

    <section data-section="buttons">
      <h2>按钮 · PgButton</h2>
      <p class="note">三级：深色实心（每页最多一个）、描边、纯文字。危险操作是红色描边，没有实心红。</p>
      <div class="row">
        <PgButton variant="solid"><template #icon><Plus /></template>新建 Agent</PgButton>
        <PgButton>导入</PgButton>
        <PgButton variant="text">下载示例</PgButton>
        <PgButton danger>删除</PgButton>
        <PgButton variant="text" danger>移除</PgButton>
      </div>
      <div class="row">
        <PgButton variant="solid" disabled>允许</PgButton>
        <PgButton disabled>导入</PgButton>
        <PgButton variant="text" disabled>下载示例</PgButton>
        <PgButton variant="solid" :loading="saving" data-testid="save" @click="save">{{ saving ? "正在保存…" : "保存" }}</PgButton>
        <PgButton variant="solid" size="sm">小号</PgButton>
        <PgButton size="sm">重试</PgButton>
      </div>
    </section>

    <section data-section="icon-buttons">
      <h2>只有图标的按钮 · PgIconButton，和提示 · v-tip</h2>
      <p class="note">必须有名字；32 或 28。悬停半秒出提示，在相邻的按钮之间移动不用再等，键盘聚焦立即出现。</p>
      <div class="row">
        <PgIconButton label="复制"><Copy /></PgIconButton>
        <PgIconButton label="编辑后重发"><Pencil /></PgIconButton>
        <PgIconButton label="重新回答" shortcut="⌘R"><Retry /></PgIconButton>
        <PgIconButton label="更多" active aria-pressed="true"><More /></PgIconButton>
        <PgIconButton label="删除" disabled><Trash /></PgIconButton>
        <span class="gap" />
        <PgIconButton label="复制" :size="28"><Copy /></PgIconButton>
        <PgIconButton label="编辑后重发" :size="28"><Pencil /></PgIconButton>
        <PgIconButton label="提示在下方" :size="28" tip-placement="bottom"><Retry /></PgIconButton>
      </div>
      <div class="row">
        <span v-tip="'/Users/me/projects/discover-agent/pogo/web/ui/src/components/base/PgIconButton.vue'" class="truncated">
          /Users/me/projects/discover-agent/pogo/web/ui/src/components/base/PgIconButton.vue
        </span>
        <PgButton v-tip="{ text: '停止', shortcut: 'Esc' }">带快捷键的提示</PgButton>
      </div>
    </section>

    <section data-section="menus">
      <h2>菜单 · PgMenu</h2>
      <p class="note">行高 36、40（右侧带说明）、56（两行）。当前项深色对勾。上下键移动，Enter 确认，Esc 关闭，焦点回到按钮。</p>
      <div class="row">
        <PgMenu :items="askItems" :width="320" @select="(key) => { ask = key; lastChoice = key; }">
          <template #trigger="{ props }"><PgButton v-bind="props" data-testid="menu-ask">什么时候问我：{{ askLabel }}</PgButton></template>
        </PgMenu>
        <PgMenu :items="modelItems" :width="300" @select="(key) => { if (key !== 'manage') model = key; lastChoice = key; }">
          <template #trigger="{ props }"><PgButton v-bind="props" data-testid="menu-model">模型：{{ model }}</PgButton></template>
        </PgMenu>
        <PgMenu :items="sessionItems" label="会话的更多操作" placement="bottom-end" @select="(key) => (lastChoice = key)">
          <template #trigger="{ props }"><PgIconButton v-bind="props" label="更多" data-testid="menu-session"><More /></PgIconButton></template>
        </PgMenu>
        <span class="note" data-testid="last-choice">上一次选的：{{ lastChoice }}</span>
      </div>
    </section>

    <section data-section="segmented">
      <h2>分段 · PgSegmented，和标签页 · PgTabs</h2>
      <p class="note">分段用来缩小一个列表或切换视图；标签页用来切换一页里的几个部分。都只占一个 Tab 位，方向键在里面移动。</p>
      <div class="row">
        <PgSegmented v-model="status" label="按状态筛选" :options="[{ value: 'all', label: '全部' }, { value: 'ready', label: '已发布' }, { value: 'draft', label: '草稿' }]" />
        <PgSegmented v-model="view" label="切换视图" icon-only :options="[{ value: 'grid', label: '卡片视图', icon: Grid }, { value: 'list', label: '列表视图', icon: List }]" />
        <span class="note">筛选 {{ status }} · 视图 {{ view }}</span>
      </div>
      <PgTabs id="demo" v-model="tab" label="模型配置的几个部分" :tabs="[{ value: 'providers', label: '接口' }, { value: 'models', label: '模型', count: 3 }, { value: 'file', label: '配置文件' }]" />
      <div :id="`demo-panel-${tab}`" class="panel" role="tabpanel" :aria-labelledby="`demo-tab-${tab}`" tabindex="0">这里是“{{ tab }}”这一部分的内容。</div>
    </section>

    <section data-section="toast">
      <h2>轻提示 · toast()</h2>
      <p class="note">底部居中，一次一条，4 秒；鼠标停在上面时暂停；可以带一个动作。</p>
      <div class="row">
        <PgButton data-testid="toast-plain" @click="toast('已复制', { tone: 'success' })">已复制</PgButton>
        <PgButton data-testid="toast-action" @click="toast('会话已删除', { action: { label: '撤销', run: () => toast('已恢复') } })">带一个动作</PgButton>
        <PgButton data-testid="toast-error" @click="toast('没有保存成功', { tone: 'error', action: { label: '重试', run: save } })">出错</PgButton>
      </div>
    </section>

    <section data-section="dot">
      <h2>进行中 · PgBreathingDot</h2>
      <p class="note">全站唯一一直在动的东西：1.6 秒一次。系统开着“减少动态效果”时是不动的实心点。转圈只留在按钮里。</p>
      <div class="row">
        <span class="status"><PgBreathingDot halo />正在读取 login.ts<span class="note">8 秒</span></span>
        <span class="status"><PgBreathingDot :size="6" />正在运行</span>
        <span class="status"><PgBreathingDot tone="muted" />在等别人确认</span>
        <span class="status"><PgBreathingDot tone="warning" label="等你确认" />（单独出现时带名字）</span>
      </div>
    </section>

    <section data-section="empty">
      <h2>空的地方 · PgEmpty</h2>
      <p class="note">面板里还什么都没有、没找到、没读到时的一块：32 见方的图标底、标题、一句话、一个动作，画在第一行会在的位置（离面板左边 16），没有自己的框。读取失败时图标底换成危险色。</p>
      <div class="row" style="align-items: flex-start">
        <div style="width: 320px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card)">
          <PgEmpty :icon="Lightning" title="还没有快捷方式" body="把常用的背景、流程和要求存在这里，点一下就作为引用放进输入框。"><template #action><PgButton>新建快捷方式</PgButton></template></PgEmpty>
        </div>
        <div style="width: 320px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card)">
          <PgEmpty :icon="Warning" tone="danger" title="没有读到" body="网络断开了，或者服务还没起来。"><template #action><PgButton>重试</PgButton></template></PgEmpty>
        </div>
        <div style="width: 320px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card)">
          <PgEmpty :icon="Skill" body="当前会话未启用技能。" />
        </div>
      </div>
    </section>

    <section data-section="element">
      <h2>Element Plus 的同类控件</h2>
      <p class="note">还没换成上面这些的地方，画法跟着走：主按钮深色实心，危险按钮红色描边，开关、复选、单选不用强调色，菜单从按钮的角长出来。</p>
      <div class="row">
        <el-button type="primary">保存</el-button>
        <el-button>取消</el-button>
        <el-button type="danger">删除</el-button>
        <el-button type="primary" text>文字按钮</el-button>
        <el-button type="primary" disabled>不可用</el-button>
        <el-dropdown trigger="click">
          <el-button data-testid="el-dropdown">下拉菜单</el-button>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item>置顶</el-dropdown-item>
              <el-dropdown-item>重命名</el-dropdown-item>
              <el-dropdown-item divided>删除</el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
        <el-button data-testid="el-dialog" @click="dialog = true">打开对话框</el-button>
        <el-button data-testid="el-confirm" @click="confirmDelete">确认框</el-button>
      </div>
      <div class="row">
        <el-switch v-model="sampleSwitch" />
        <el-checkbox v-model="sampleCheck">允许读取文件</el-checkbox>
        <el-radio-group v-model="sampleRadio">
          <el-radio value="always">每步都问</el-radio>
          <el-radio value="commands">只问命令</el-radio>
        </el-radio-group>
        <el-radio-group v-model="sampleSegment">
          <el-radio-button value="preview">预览</el-radio-button>
          <el-radio-button value="source">源码</el-radio-button>
        </el-radio-group>
      </div>
      <div class="row">
        <el-input v-model="sampleName" placeholder="例如：研究助手" style="width: 220px" />
        <el-select v-model="sampleModel" style="width: 220px">
          <el-option value="demo-model" label="demo-model" />
          <el-option value="demo-fast" label="demo-fast" />
          <el-option value="demo-vision" label="demo-vision" />
        </el-select>
      </div>
      <el-dialog v-model="dialog" title="删除这个会话？" width="420">
        <p class="dialog-body">“评估这个工作区”和其中的 3 轮对话会被删除，无法恢复。工作区里的文件不受影响。</p>
        <template #footer>
          <PgButton @click="dialog = false">取消</PgButton>
          <PgButton danger @click="dialog = false">删除</PgButton>
        </template>
      </el-dialog>
    </section>

    <section data-section="tokens">
      <h2>变量</h2>
      <div class="tokens">
        <div>
          <h3>字号</h3>
          <p v-for="[name, label, spec] in sizes" :key="name" class="type-row">
            <span class="note">{{ label }}</span>
            <span :style="{ fontSize: `var(--pg-font-${name})`, lineHeight: `var(--pg-line-${name})`, fontFamily: name === 'code' ? 'var(--pg-mono)' : undefined, fontWeight: name === 'title' ? 600 : undefined }">把代码讲明白 Aa 123</span>
            <span class="note">{{ spec }}</span>
          </p>
        </div>
        <div>
          <h3>圆角</h3>
          <div class="row">
            <span v-for="[name, label] in radii" :key="name" class="radius"><i :style="{ borderRadius: `var(--pg-radius-${name})` }" />{{ label }}</span>
          </div>
          <h3>文字颜色</h3>
          <div class="inks">
            <span v-for="[token, label] in inks" :key="token" :style="{ color: `var(${token})` }">{{ label }} Aa</span>
          </div>
          <div class="inks on-page">
            <span v-for="[token, label] in inks" :key="token" :style="{ color: `var(${token})` }">{{ label }} Aa</span>
          </div>
        </div>
      </div>
    </section>
  </main>
</template>

<style scoped>
.gallery {
  max-width: 1080px;
  margin: 0 auto;
  padding: 32px 24px 120px;
  background: var(--el-bg-color);
  min-height: 100vh;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
}
.gallery-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 24px;
}
h1 {
  margin: 0;
  font-size: var(--pg-font-title);
  line-height: var(--pg-line-title);
  font-weight: 600;
}
h2 {
  margin: 0;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
}
h3 {
  margin: 16px 0 8px;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-weight: 600;
  color: var(--el-text-color-secondary);
}
p {
  margin: 4px 0 0;
  color: var(--el-text-color-regular);
}
section {
  margin-top: 32px;
  padding-top: 24px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.note {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
  margin-top: 16px;
}
.gap {
  width: 24px;
}
.skin {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
}
.skin select {
  height: 32px;
  padding: 0 8px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font: inherit;
}
.truncated {
  max-width: 260px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--pg-mono);
  font-size: var(--pg-font-code);
  color: var(--el-text-color-regular);
}
.status {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.panel {
  margin-top: 12px;
  padding: 16px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  color: var(--el-text-color-regular);
}
.dialog-body {
  margin: 0;
}
.tokens {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 32px;
}
.type-row {
  display: grid;
  grid-template-columns: 48px 1fr 120px;
  align-items: center;
  gap: 12px;
  margin: 0;
  padding: 8px 0;
  border-bottom: 1px solid var(--el-border-color-extra-light);
  color: var(--el-text-color-primary);
}
.radius {
  display: inline-flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-regular);
}
.radius i {
  width: 72px;
  height: 48px;
  border: 1px solid var(--el-border-color-hover);
  background: var(--el-bg-color);
}
.inks {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 8px 12px;
  padding: 12px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  font-size: var(--pg-font-aux);
  font-weight: 500;
}
.inks.on-page {
  margin-top: 8px;
  background: var(--el-bg-color-page);
}
</style>
