import * as React from 'react';

/**
 * Whether the console is showing its dark theme, so embedded monaco editors
 * (which do not inherit CSS variables) can match it (ovn-recon-ehy).
 *
 * The console stamps `pf-v6-theme-dark` on the root element — including when
 * the user's setting is "system" — so the class is the authoritative signal.
 * With no theme class the console is light, whatever the OS prefers: a 5.0 console
 * set to light stamps neither class, and following prefers-color-scheme there drew
 * a dark editor on a light page.
 */
const isDarkNow = (): boolean => {
    const classes = document.documentElement.classList;
    // Both PF6 and the older PF5-era class names, so a console version drift
    // cannot silently flip the editors to the wrong theme.
    if (classes.contains('pf-v6-theme-dark') || classes.contains('pf-theme-dark')) return true;
    return false;
};

export const useIsDarkTheme = (): boolean => {
    const [dark, setDark] = React.useState<boolean>(isDarkNow);

    React.useEffect(() => {
        const update = () => setDark(isDarkNow());
        // Live theme switches: the console rewrites the root class list.
        const observer = new MutationObserver(update);
        observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
        return () => observer.disconnect();
    }, []);

    return dark;
};
