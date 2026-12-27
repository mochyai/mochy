import type { ExactLocaleShape } from '../../types'
import { zhChatSession } from '../zh-CN/chatSession'

const raw = {
  'session.bgTask.running': 'Running in background',
  'session.bgTask.completed': 'Completed',
  'session.bgTask.failed': 'Failed',
  'session.bgTask.cancelled': 'Cancelled',
  'session.bgTask.timed_out': 'Timed out',
  'session.bgTask.interrupted': 'Interrupted',
  'session.monitor.end.done': 'Completed',
  'session.monitor.end.expired': 'Expired',
  'session.monitor.end.cancelled': 'Cancelled',
  'session.monitor.end.check_failing': 'Repeated check failures',
  'session.monitor.end.environment_gone': 'Environment unavailable',
  'session.monitor.end.exited': 'Command exited',
  'session.monitor.end.branch_deleted': 'Conversation deleted',
  'session.monitor.end.failed': 'Failed',
  'session.monitor.schedule.day': '{month}/{day}',
  'session.monitor.schedule.unitDay': 'd',
  'session.monitor.schedule.unitHour': 'h',
  'session.monitor.schedule.unitMinute': 'min',
  'session.monitor.schedule.unitSecond': 's',
  'session.monitor.schedule.interval': '{count} {unit}',
  'session.monitor.schedule.cronDaily': 'Daily',
  'session.monitor.schedule.cronWeekdays': 'Weekdays',
  'session.monitor.schedule.withZone': '{text} ({zone})',
  'session.monitor.schedule.stream': 'Streaming',
  'session.monitor.schedule.every': 'Every {interval}',
  'session.monitor.schedule.at': 'At {datetime}',
  'session.monitor.schedule.checking': 'Checking',
  'session.monitor.schedule.next': 'Next {time}',
  'session.notice.bgTaskWithStatus': 'Background task: {status}',
  'session.notice.bgTaskDefault': 'Background task notification',
  'session.notice.todoReminder': 'Reminded agent to update tasks',
  'session.notice.memoryLoaded': 'Loaded memory',
  'session.notice.subagentContext': 'Attached delegation context',
  'session.notice.skillUpdated': 'Skills updated',
  'session.notice.skillAddedList': 'Added skills: {items}',
  'session.notice.skillUpdatedList': 'Updated skills: {items}',
  'session.notice.skillRemovedList': 'Removed skills: {items}',
  'session.notice.skillSegAdded': 'added {items}',
  'session.notice.skillSegUpdated': 'updated {items}',
  'session.notice.skillSegRemoved': 'removed {items}',
  'session.notice.skillChanged': 'Skills changed: {segments}',
  'session.notice.listSep': ', ',
  'session.notice.segmentSep': '; ',
  'session.notice.bgTaskInput': 'Background command may be waiting for input',
  'session.notice.monitorFired': 'Monitor triggered: {name}',
  'session.notice.monitorProcessLost': 'Process lost',
  'session.notice.monitorStopped': 'Monitor stopped ({reason}): {name}',
  'session.notice.systemFallback': 'System notice',
  'session.imageRef.defaultAlt': 'Reference image',
  'session.imageRef.modelUnsupported':
    'The current model does not support reference images. Switch to an image-editing model first.',
  'session.imageRef.notSaved':
    'This image is not saved in the conversation and cannot be referenced',
  'session.imageRef.composerUnavailable': 'Composer is currently unavailable',
  'session.imageRef.added': 'Added as reference image',
  'session.demo.title': 'UI Capability Showcase',
  'session.demo.userPrompt':
    'Showcase reasoning, Markdown rendering, and all built-in tool call views',
  'session.demo.planUpdated': 'Plan updated',
  'session.demo.todo1': 'Verify default showcase entry',
  'session.demo.todo2': 'Combine reasoning and Markdown demo',
  'session.demo.todo3': 'Cover all tool call samples',
  'session.demo.reasoning': `The user wants to inspect the default showcase conversation. Let me break down the visible capabilities first.

**Breakdown:**
- Merge the default demos into a single conversation
- Cover both reasoning and Markdown body rendering
- Include all built-in friendly tool call views

**Data notes:**
- An assistant message can carry content, reasoning_content, and tool_calls together
- The demo session needs no backend session ID
- Completed args/result pairs run through the standard render pipeline`,
} as const

export const enChatSession: ExactLocaleShape<typeof zhChatSession, typeof raw> = raw
