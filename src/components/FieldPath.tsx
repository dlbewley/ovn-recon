import * as React from 'react';

/** A field's path in a resource, in code, which wraps after a dot rather than inside a name. */
const FieldPath: React.FC<{ path: string }> = ({ path }) => (
    <code style={{ fontSize: 'var(--pf-t--global--font--size--sm)', overflowWrap: 'anywhere' }}>
        {path.split('.').map((part, index) => (
            <React.Fragment key={`${index}-${part}`}>{index > 0 && <>.<wbr /></>}{part}</React.Fragment>
        ))}
    </code>
);

export default FieldPath;
