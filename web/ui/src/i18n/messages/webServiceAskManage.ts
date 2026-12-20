// What an Agent asks its owner to do that the panel alone did before — put a
// data backup back, delete the service, take a secret's value away — on the
// same card as its other requests (agent/webServiceAsks.ts), and what the
// steps of its own management of a service are called: reading the backups,
// making one, a package of a version written into the workspace, reading what
// it asked for. Kept apart from webServiceAsk so that each grows on its own.
export default {
  namespace: "webServiceAskManage",
  messages: {
    "zh-CN": {
      title: {
        restore: "把“{name}”的数据恢复到 {at} 的备份吗？",
        delete: "删除服务“{name}”吗？",
        unset_secret: "删掉“{name}”的密钥 {secret} 吗？",
      },
      fact: {
        backup: "备份：{at} · {size}",
        backupKept: "现在的数据会先另存一份备份，需要时还能换回来",
        gone: "{versions} 个版本、{backups} 个备份和运行数据都会删掉",
        goneNoData: "{versions} 个版本会删掉；它还没有运行数据",
        secretSaved: "{secret} 现在有值 · {at} 保存",
      },
      note: {
        restore: "运行中的服务会先停下，换上备份的数据再启动。",
        delete: "删掉以后不能撤回，地址也会失效。",
        unsetRestart: "删掉后会重启；用到这个值的地方会出错。",
      },
      answer: { restore: "恢复数据", delete: "删除", unset_secret: "删掉密钥", unset_secretRestart: "删掉并重启" },
      anyway: { restore: "仍然恢复", delete: "仍然删除", unset_secret: "仍然删掉" },
      decline: { restore: "先不恢复", delete: "先不删", unset_secret: "先不删" },
      verb: { restore: "恢复数据", delete: "删除服务", unset_secret: "删除密钥", backups: "查看备份", backup: "备份数据", export: "导出服务包", requests: "查看申请", versions: "查看版本", diff: "对比版本" },
      doing: { restore: "正在恢复数据", delete: "正在删除服务", unset_secret: "正在删除密钥", backups: "正在查看备份", backup: "正在备份数据", export: "正在导出服务包", requests: "正在查看申请", versions: "正在查看版本", diff: "正在对比版本" },
      outcome: { restore: "已开始恢复数据", delete: "已删除", unset_secret: "已删掉密钥 {secret}" },
      declined: { restore: "没有恢复", delete: "没有删除", unset_secret: "没有删掉" },
      failed: { restore: "同意了，但没恢复成", delete: "同意了，但没删成", unset_secret: "同意了，但没删成" },
      unneeded: { unset_secret: "这个密钥本来就没有值" },
    },
    en: {
      title: {
        restore: "Restore “{name}”'s data to the backup of {at}?",
        delete: "Delete the service “{name}”?",
        unset_secret: "Remove secret {secret} from “{name}”?",
      },
      fact: {
        backup: "Backup: {at} · {size}",
        backupKept: "The data it has now is backed up first, so it can be put back",
        gone: "{versions} versions, {backups} backups and its running data are deleted",
        goneNoData: "{versions} versions are deleted; it has no running data yet",
        secretSaved: "{secret} has a value · saved {at}",
      },
      note: {
        restore: "A running service stops, gets the backup's data and starts again.",
        delete: "This cannot be undone, and its address stops working.",
        unsetRestart: "It restarts afterwards; whatever uses the value will fail.",
      },
      answer: { restore: "Restore data", delete: "Delete", unset_secret: "Remove secret", unset_secretRestart: "Remove and restart" },
      anyway: { restore: "Restore anyway", delete: "Delete anyway", unset_secret: "Remove anyway" },
      decline: { restore: "Not now", delete: "Not now", unset_secret: "Not now" },
      verb: { restore: "Restore data", delete: "Delete service", unset_secret: "Remove secret", backups: "List backups", backup: "Back up data", export: "Export package", requests: "List requests", versions: "List versions", diff: "Compare versions" },
      doing: { restore: "Restoring data", delete: "Deleting service", unset_secret: "Removing secret", backups: "Listing backups", backup: "Backing up data", export: "Exporting package", requests: "Listing requests", versions: "Listing versions", diff: "Comparing versions" },
      outcome: { restore: "Restoring data", delete: "Deleted", unset_secret: "Removed secret {secret}" },
      declined: { restore: "Not restored", delete: "Not deleted", unset_secret: "Not removed" },
      failed: { restore: "Accepted, but not restored", delete: "Accepted, but not deleted", unset_secret: "Accepted, but not removed" },
      unneeded: { unset_secret: "This secret had no value" },
    },
  },
};
