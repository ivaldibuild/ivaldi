UPDATE credentials.secret_stores
  SET access = jsonb_set(access, '{mode}', '"agent"')
  WHERE access->>'mode' = 'runtime_agent';
