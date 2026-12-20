import { defineAsyncComponent, type Component } from "vue";
import LazyPart from "./LazyPart.vue";

/** A part of a page: nothing for the moment it usually takes, then that it is on its way, or why it is not there. */
const part = <T extends Component>(loader: () => Promise<{ default: T }>) =>
  defineAsyncComponent<T>({ loader: () => loader().then(module => module.default), loadingComponent: LazyPart, errorComponent: LazyPart, delay: 300 });

/**
 * What the panel can do without while it shows the list, or how a service is:
 * fetched when it is first looked at.
 */
export const BuildDetail = part(() => import("./BuildDetail.vue"));
export const BackupsBlock = part(() => import("./BackupsBlock.vue"));
export const ConfigTab = part(() => import("./ConfigTab.vue"));
export const FilesTab = part(() => import("./FilesTab.vue"));
export const LogsTab = part(() => import("./LogsTab.vue"));
export const SiteBuilds = part(() => import("./SiteBuilds.vue"));
export const SiteResources = part(() => import("./SiteResources.vue"));
export const UnitResources = part(() => import("./UnitResources.vue"));
export const VersionDetail = part(() => import("./VersionDetail.vue"));
export const VersionsTab = part(() => import("./VersionsTab.vue"));

/** The dialogs come together, before the first of them is opened: one that could not be fetched is told where it was asked for. */
export const fetchDialogs = () => import("./dialogs");
export const CopyVersionDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.CopyVersionDialog));
export const DeleteDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.DeleteDialog));
export const ExportDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.ExportDialog));
export const ImportDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.ImportDialog));
export const KeptDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.KeptDialog));
export const MoreTimeDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.MoreTimeDialog));
export const NewServiceDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.NewServiceDialog));
export const RenameDialog = defineAsyncComponent(() => fetchDialogs().then(all => all.RenameDialog));
