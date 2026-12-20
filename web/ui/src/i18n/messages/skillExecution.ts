export default {
  namespace: 'skillExecution',
  messages: {
    'zh-CN': {
      host: '运行平台：{platform}',
      expected: '部署声明：{platform}',
      mismatch: '与运行平台不一致',
      supported: '支持平台：{platforms}',
      notConfigured: "服务器的工具执行环境尚未就绪，带工具的技能暂时不会列出，也无法添加。",
    },
    en: {
      host: 'Runtime platform: {platform}',
      expected: 'Deployment target: {platform}',
      mismatch: 'Does not match the runtime platform',
      supported: 'Supported platforms: {platforms}',
      notConfigured: "The server’s tool execution environment is not ready. Skills with tools are hidden and cannot be added yet.",
    },
  },
};
