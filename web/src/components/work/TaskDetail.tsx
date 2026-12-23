export function TaskDetail({ project, id, onClose }: { project: string; id: string; onClose: () => void }) {
  return <button type="button" onClick={onClose}>{project} {id}</button>;
}
