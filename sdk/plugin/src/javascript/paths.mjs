// Remote workers may use a different sandbox on every invocation.
// Only the logical repository root belongs in evaluation results.
import { relative as fromRoot, resolve as fullPath, join as under } from 'node:path';
const [up, logicalRoot] = process.argv.splice(2, 2);
const physicalRoot = fullPath(up);
function repositoryPath(file) {
  const path = fromRoot(physicalRoot, file);
  if (path === '..' || path.startsWith('../')) {
    // Keep outside paths distinguishable for the planner. It may ignore
    // an unused output directory of a noEmit or claimed project.
    return path;
  }
  return under(logicalRoot || '/', path);
}
