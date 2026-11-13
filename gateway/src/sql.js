// RBI supervisory SQL: read-only queries straight over the YugabyteDB state
// store of an observer peer. This is the DRUNIX differentiator — LevelDB
// cannot query and CouchDB cannot aggregate; the SQL state DB turns portfolio
// supervision into one SELECT.

import pg from 'pg';

const pool = new pg.Pool({
  host: process.env.YB_HOST ?? 'localhost',
  port: Number(process.env.YB_PORT ?? 5433),
  database: process.env.YB_DB ?? 'yugabyte',
  user: process.env.YB_USER ?? 'yugabyte',
  password: process.env.YB_PASSWORD ?? 'yugabyte',
  max: 3,
});

// Only statements that begin with SELECT or WITH are allowed through; this
// endpoint impersonates a supervisor, and supervisors read.
const READ_ONLY = /^\s*(select|with)\b/i;

export async function runSupervisoryQuery(sql) {
  if (!READ_ONLY.test(sql)) {
    const err = new Error('only read-only SELECT/WITH queries are allowed on the supervisory endpoint');
    err.status = 403;
    throw err;
  }
  const client = await pool.connect();
  try {
    await client.query('SET TRANSACTION READ ONLY');
    const result = await client.query({ text: sql, rowMode: 'array' });
    return {
      columns: result.fields.map((f) => f.name),
      rows: result.rows.slice(0, 500),
      rowCount: result.rowCount,
    };
  } finally {
    client.release();
  }
}

// listStateTables helps the demo find where the peer writes world state.
export async function listStateTables() {
  const { rows } = await pool.query(
    `SELECT table_schema, table_name FROM information_schema.tables
     WHERE table_schema NOT IN ('pg_catalog', 'information_schema')
     ORDER BY table_schema, table_name`);
  return rows;
}
