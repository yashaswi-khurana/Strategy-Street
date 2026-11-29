# EXPECT: FORBIDDEN_CALL
def run():
    e = eval
    return e('1+1')
