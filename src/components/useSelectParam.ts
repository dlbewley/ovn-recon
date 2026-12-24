import * as React from 'react';
import { useLocation, useNavigate } from 'react-router';

import { readSelectParam, withSelectParam } from './selectParam';

/*
 * The hook half of the `select` deep link (ovn-recon-s3t.16). The parameter's
 * format and its pure helpers are in selectParam.ts; import them from there.
 */

export interface SelectionDeepLink<T> {
    /** The page's current selection, or null when the drawer is closed. */
    selected: T | null;
    /** The URL value for a selection. */
    encode: (selection: T) => string;
    /**
     * The selection a URL value names in the page's current model, or null when
     * the model does not (yet) contain it. Called whenever a value is pending, so
     * it can answer from whatever the page has loaded so far.
     */
    resolve: (value: string) => T | null;
    /** Select, open the drawer and reveal: the page's own drawer-navigation path. */
    apply: (selection: T) => void;
}

/**
 * Keep a page's selection and the `select` query parameter in step.
 *
 * - A value in the URL on mount, or arriving later from a navigation this hook
 *   did not make, is pending until the first model that contains it; then it is
 *   applied once. A value no model contains stays pending, which only means it
 *   is ignored: nothing errors, and the user's next selection replaces it.
 * - While nothing is pending, every selection change is mirrored into the URL
 *   with replace, and closing the drawer removes the parameter.
 */
export const useSelectionDeepLink = <T>({ selected, encode, resolve, apply }: SelectionDeepLink<T>): void => {
    const location = useLocation();
    const navigate = useNavigate();
    const urlValue = readSelectParam(location.search);

    const [pending, setPending] = React.useState<string | null>(urlValue);

    // The location as this hook last saw or wrote it; a difference is a
    // navigation someone else made.
    const observed = React.useRef({ pathname: location.pathname, value: urlValue });

    // The value of the current selection, as the URL would carry it.
    const selectedValue = selected === null ? null : encode(selected);

    // The user picking something while a link is pending wins over the link.
    const previousSelectedValue = React.useRef(selectedValue);
    React.useEffect(() => {
        if (selectedValue !== previousSelectedValue.current && selectedValue !== null) {
            setPending(null);
        }
        previousSelectedValue.current = selectedValue;
    }, [selectedValue]);

    React.useEffect(() => {
        const seen = observed.current;
        if (location.pathname !== seen.pathname || urlValue !== seen.value) {
            // Someone else navigated: a new select is a request; anything else
            // is left alone rather than overwritten with a selection that may
            // belong to the page we just left.
            observed.current = { pathname: location.pathname, value: urlValue };
            if (urlValue !== null) setPending(urlValue);
            return;
        }
        if (pending !== null || selectedValue === urlValue) return;
        observed.current = { pathname: location.pathname, value: selectedValue };
        navigate(
            {
                pathname: location.pathname,
                search: withSelectParam(location.search, selectedValue),
                hash: location.hash,
            },
            { replace: true, state: location.state },
        );
    }, [location, urlValue, pending, selectedValue, navigate]);

    // No dependency list: resolve answers from the page's latest model, and the
    // guard makes this a no-op whenever nothing is pending.
    React.useEffect(() => {
        if (pending === null) return;
        const target = resolve(pending);
        if (target === null) return;
        setPending(null);
        apply(target);
    });
};
