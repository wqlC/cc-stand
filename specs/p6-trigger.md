# P6 高级触发规则

群机器人与群成员独立加载，发送人和被 @ 人共用浮层多选，验证展开、搜索和连续选择不挤动表单，验证机器人身份保存、回显和名单读取失败时的降级。
目标是让对话 CC 的可视化规则复用 trigger_match，按 Open ID 判断发送人、真实提及和关键词组合。用户授权开发、测试和优化，本地仅更新独立 4.0，不改存量 CC。
入口索引：ConversationStandControl → cc.ts → CCWhen → deriveCCSub → matchesTrigger / classifyRoute → P5。预览只读绑定历史，使用同一 evaluateTriggerNode，不写入任务或调用模型。验证包括规则组合、历史读回、语义前置拦截、编辑回显和退出兼容。

实现见 [触发规则设计](../docs/trigger-matcher-design.md)。群成员改为从绑定群分页读取，在弹框按姓名选择，保留原规则 ID，不再用历史消息建立候选。检查取消、组间连接词、保存回读与账号权限。触发与上下文继续遵循原 CC 策略，验收方式见 [验证规范](../docs/agent-interaction-verification.md)。
