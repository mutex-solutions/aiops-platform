# Host runbook: what changed on a host, for logs in VictoriaLogs

For an incident on a host, `host:ext/<id>`, whose logs are in VictoriaLogs and are read through the tools of
this pack. The queries are in LogsQL. In each one replace `HOST` with the value of the label `host_id` of the
alert. The collector of the site has to put the same `host_id` on the lines, as a stream field where it can.
Every tool needs `start` in RFC 3339, and takes `end`.

Nothing in this system has read these lines before you. On a host the lines below are the only record of a
change.

## 1. Ask first what changed

Read from two hours before the alert started to ten minutes after it, the oldest line first. Everything that
changed, with `query`:

```logsql
{host_id="HOST"} evidence:change | sort by (_time)
```

One source at a time, where that is too much: packages, units of the service manager, and commands with raised
privileges.

```logsql
{host_id="HOST"} evidence:change source:package | sort by (_time)
```

```logsql
{host_id="HOST"} evidence:change source:unit operation:in(stop, restart, reload, enable, disable) | sort by (_time)
```

```logsql
{host_id="HOST"} evidence:change source:"privileged-command" | sort by (_time)
```

What was touched, in one answer, with `field_values` and the field `target`:

```logsql
{host_id="HOST"} evidence:change
```

If that finds nothing, ask `streams` for `{host_id="HOST"}`, and `field_names` for the fields that the lines
have: a site whose collector sets no `evidence` has the same facts in the ordinary lines of the package
manager and of the service manager.

## 2. What the host says of itself

Errors around the start of the alert, and when they began, with `query` and then with `hits` and a `step` of
`5m`:

```logsql
{host_id="HOST"} level:in(emerg, alert, crit, error) | sort by (_time)
```

The lines of one service:

```logsql
{host_id="HOST"} unit:"NAME.service" | sort by (_time)
```

## 3. What these lines do not say

- An empty result means that no evidence was found, never that nothing changed.
- A line is a lead and no proof: any account of the host can write one.
- Files that were edited by hand, containers and what was done in a shell of root are not covered.

## 4. What goes into the answer

- The change that you hold responsible, with its time, its line, and how long before the first sign of
  trouble it was.
- What would have to be there if you were right, and whether you saw it.
- The step that repairs it, as a command for a person. No action runs on a host from here.
