// The five templates the server seeds into a fresh workspace (web/studio.go,
// builtinStudioTemplates). zh-CN holds exactly the seeded name and description:
// agent/builtinTemplates.ts recognises a seeded template by them, and shows it
// in the reader's language while it still carries them.
export default {
  namespace: "agentTemplates",
  messages: {
    "zh-CN": {
      writing: { name: "写作伙伴", description: "润色、改写与结构建议，让文字更干净有力。" },
      research: { name: "研究助手", description: "拆解复杂问题，区分事实与假设，给出有依据的结论。" },
      code: { name: "代码讲解", description: "把代码讲明白：整体思路、关键逻辑与风险点。" },
      planning: { name: "工作规划", description: "把目标拆成步骤，排定优先级，盯住里程碑。" },
      malware: { name: "恶意代码分析", description: "样本检索、能力标签、反编译与 Yara 规则的静态分析工作流。" },
    },
    "zh-TW": {
      writing: { name: "寫作夥伴", description: "潤色、改寫與結構建議，讓文字更乾淨有力。" },
      research: { name: "研究助手", description: "拆解複雜問題，區分事實與假設，給出有依據的結論。" },
      code: { name: "程式碼講解", description: "把程式碼講明白：整體思路、關鍵邏輯與風險點。" },
      planning: { name: "工作規劃", description: "把目標拆成步驟，排定優先順序，盯住里程碑。" },
      malware: { name: "惡意程式分析", description: "樣本檢索、能力標籤、反編譯與 Yara 規則的靜態分析工作流程。" },
    },
    en: {
      writing: { name: "Writing partner", description: "Polishing, rewriting and structure suggestions for cleaner, stronger prose." },
      research: { name: "Research assistant", description: "Breaks down complex questions, separates facts from assumptions and reaches grounded conclusions." },
      code: { name: "Code explainer", description: "Makes code clear: the overall approach, the key logic and the risks." },
      planning: { name: "Work planner", description: "Turns goals into steps, sets priorities and keeps track of milestones." },
      malware: { name: "Malware analysis", description: "A static-analysis workflow: sample lookup, capability tags, decompilation and Yara rules." },
    },
    ja: {
      writing: { name: "文章のパートナー", description: "推敲、書き直し、構成の提案で、文章をすっきり力強くします。" },
      research: { name: "リサーチアシスタント", description: "複雑な問いを分解し、事実と仮定を分けて、根拠のある結論を出します。" },
      code: { name: "コード解説", description: "コードをわかりやすく説明します：全体の考え方、要となるロジック、リスク。" },
      planning: { name: "作業計画", description: "目標を手順に分け、優先順位を決め、マイルストーンを追います。" },
      malware: { name: "マルウェア解析", description: "検体の検索、機能タグ、逆コンパイル、Yara ルールによる静的解析のワークフロー。" },
    },
    ko: {
      writing: { name: "글쓰기 파트너", description: "다듬기, 고쳐 쓰기, 구성 제안으로 글을 더 깔끔하고 힘 있게 만듭니다." },
      research: { name: "리서치 도우미", description: "복잡한 문제를 나누고 사실과 가정을 구분해 근거 있는 결론을 냅니다." },
      code: { name: "코드 해설", description: "코드를 알기 쉽게 설명합니다: 전체 흐름, 핵심 로직, 위험한 부분." },
      planning: { name: "업무 계획", description: "목표를 단계로 나누고 우선순위를 정해 마일스톤을 챙깁니다." },
      malware: { name: "악성 코드 분석", description: "샘플 검색, 기능 태그, 디컴파일, Yara 규칙으로 하는 정적 분석 워크플로." },
    },
    de: {
      writing: { name: "Schreibpartner", description: "Überarbeiten, Umschreiben und Gliederungsvorschläge für klarere, stärkere Texte." },
      research: { name: "Recherche-Assistent", description: "Zerlegt komplexe Fragen, trennt Fakten von Annahmen und kommt zu belegten Schlüssen." },
      code: { name: "Code-Erklärer", description: "Macht Code verständlich: Gesamtansatz, zentrale Logik und Risiken." },
      planning: { name: "Arbeitsplanung", description: "Zerlegt Ziele in Schritte, setzt Prioritäten und behält Meilensteine im Blick." },
      malware: { name: "Malware-Analyse", description: "Ein Ablauf für die statische Analyse: Probensuche, Fähigkeits-Tags, Dekompilierung und Yara-Regeln." },
    },
    fr: {
      writing: { name: "Partenaire d'écriture", description: "Relecture, réécriture et conseils de structure pour un texte plus net et plus fort." },
      research: { name: "Assistant de recherche", description: "Décompose les questions complexes, distingue faits et hypothèses, et tire des conclusions étayées." },
      code: { name: "Explication de code", description: "Rend le code clair : l'approche d'ensemble, la logique clé et les risques." },
      planning: { name: "Planification", description: "Découpe les objectifs en étapes, fixe les priorités et suit les jalons." },
      malware: { name: "Analyse de logiciels malveillants", description: "Un flux d'analyse statique : recherche d'échantillons, étiquettes de capacités, décompilation et règles Yara." },
    },
    es: {
      writing: { name: "Compañero de escritura", description: "Pulir, reescribir y sugerir estructura para un texto más limpio y contundente." },
      research: { name: "Asistente de investigación", description: "Desglosa problemas complejos, separa hechos de supuestos y llega a conclusiones fundadas." },
      code: { name: "Explicación de código", description: "Explica el código con claridad: el enfoque general, la lógica clave y los riesgos." },
      planning: { name: "Planificación", description: "Divide los objetivos en pasos, fija prioridades y sigue los hitos." },
      malware: { name: "Análisis de malware", description: "Un flujo de análisis estático: búsqueda de muestras, etiquetas de capacidades, descompilación y reglas Yara." },
    },
  },
};
