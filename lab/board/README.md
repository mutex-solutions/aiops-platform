# The board

<!-- Written by "go run ./lab/board page lab/board". A change by hand is lost. -->

Users tried aiops-platform with a model of theirs on six made-up faults in a small shop, and shared how it went. This is a
smoke test, and no promise for your site.

- **Users reported these rows, and nobody checked them**, not even which model answered, or whether worse rounds were left out.
- **The answers of the cases are public.** A model may have seen them.
- **A place is a range.** Rows whose places overlap are not told apart: the difference may be chance. More rounds ask the same
  six questions again, so they do not narrow it, and among many rows some stand apart by chance too.
- **The last two lines of a table are no model.** One repeats the alert and the other always says unknown, and both read
  nothing. No row can be clearly above the first of them, not even one that is always right.
- **The settings differ from row to row.** A small context alone can lose a case.
- **Each version has a table of its own**, and no two versions are compared.

"Through the flow" counts the runs whose investigation ended by itself with an answer that could be read. "Not measured"
counts those that the lab spoiled, that the budget of the day stopped, or in which the server answered no request. The calls
and the tokens of a run are medians.

**Add a row:** [try your own model and share the result](../../docs/leaderboard.md).

No result was shared yet.
