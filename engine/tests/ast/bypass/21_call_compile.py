# EXPECT: FORBIDDEN_CALL
def run():
    return compile('1+1', '<x>', 'eval')
